package webchat

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/store"
)

// Include the configured directory and the standard per-project directories.
// Never infer a sessions root from the parent of a custom directory.
func (s *Server) sessionDirs() ([]string, error) {
	dirs := []string{}
	seen := map[string]bool{}
	addTree := func(root string) error {
		return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() && !seen[filepath.Clean(path)] {
				seen[filepath.Clean(path)] = true
				dirs = append(dirs, path)
			}
			return nil
		})
	}
	if err := addTree(s.History.PiDir); err != nil {
		return nil, err
	}
	if err := addTree(pisession.SessionsRoot("")); err != nil {
		return nil, err
	}
	return dirs, nil
}

func (s *Server) allSessions() ([]store.Session, error) {
	if s.History.PiDir == "" {
		return s.History.List("")
	}
	if !s.History.Enabled {
		return nil, nil
	}
	dirs, err := s.sessionDirs()
	if err != nil {
		return nil, err
	}
	var rows []store.Session
	seen := map[string]bool{}
	for _, dir := range dirs {
		h := s.History
		h.PiDir = dir
		items, err := h.ListResumeSummaries(nil)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.ExternalPi || seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			item.Empty = len(item.Turns) == 0
			item.Turns = nil
			rows = append(rows, item)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Updated > rows[j].Updated })
	return rows, nil
}

// Only accept complete IDs from local Hoshi-owned files. External Pi sessions
// have their own opt-in, read-only API.
var errAmbiguousSession = errors.New("ambiguous session ID")

func (s *Server) loadSession(id string) (store.Session, error) {
	return s.findSession(id, false)
}

func (s *Server) findSession(id string, rejectAmbiguous bool) (store.Session, error) {
	if s.History.PiDir == "" {
		return s.History.Load(id)
	}
	if !s.History.Enabled || id == "" {
		return store.Session{}, os.ErrNotExist
	}
	if !rejectAmbiguous {
		if cached := s.sessionPath(id); cached != "" {
			if session, err := store.OpenPiPath(cached); err == nil && !session.ExternalPi && session.ID == id {
				return session, nil
			}
			s.forgetSessionPath(id)
		}
	}
	dirs, err := s.sessionDirs()
	if err != nil {
		return store.Session{}, err
	}
	var found store.Session
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return store.Session{}, err
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			header, ok := pisession.ReadHeader(path)
			if !ok || header.ID != id {
				continue
			}
			session, err := store.OpenPiPath(path)
			if err != nil {
				return store.Session{}, err
			}
			if !session.ExternalPi && session.ID == id {
				if !rejectAmbiguous {
					s.rememberSessionPath(id, path)
					return session, nil
				}
				if found.ID != "" {
					return store.Session{}, errAmbiguousSession
				}
				found = session
			}
		}
	}
	if found.ID != "" {
		return found, nil
	}
	return store.Session{}, os.ErrNotExist
}

func (s *Server) deleteExternalPiSession(w http.ResponseWriter, webID string) {
	if !s.piEnabled() || s.LoadPiSession == nil || !s.History.Enabled {
		writeError(w, http.StatusNotFound, "Conversation not found")
		return
	}
	piKey := strings.TrimPrefix(webID, "pi-")
	loaded, err := s.LoadPiSession(piKey)
	if err != nil || loaded.Pi == nil {
		writeError(w, http.StatusNotFound, "Conversation not found")
		return
	}
	value, _ := s.locks.LoadOrStore(webID, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	if !lock.TryLock() {
		writeError(w, http.StatusConflict, store.ErrSessionBusy.Error())
		return
	}
	defer lock.Unlock()
	release, err := s.History.TrySessionTurn(store.Session{Pi: loaded.Pi})
	if err != nil {
		if errors.Is(err, store.ErrSessionBusy) {
			writeError(w, http.StatusConflict, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, "Could not lock conversation")
		}
		return
	}
	defer release()
	toDelete := store.Session{ID: loaded.Pi.Header().ID, Pi: loaded.Pi, ListPath: loaded.Pi.Path(), ExternalPi: true}
	history := s.History
	history.PiDir = filepath.Dir(loaded.Pi.Path())
	err = history.DeleteExternalPi(toDelete)
	var cacheWarning *store.DeleteCacheError
	if err != nil && !errors.As(err, &cacheWarning) {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "Conversation not found")
		} else {
			writeError(w, http.StatusInternalServerError, "Could not delete conversation")
		}
		return
	}
	if cacheWarning != nil {
		writeJSON(w, map[string]string{"warning": "cleanup_failed"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteConversation(id string, locked store.Session) error {
	session, err := s.findSession(id, true)
	if err != nil {
		return err
	}
	if session.ID != id {
		return os.ErrNotExist
	}
	history := s.History
	if history.PiDir != "" {
		if session.Pi.Path() != locked.Pi.Path() {
			return errAmbiguousSession
		}
		history.PiDir = filepath.Dir(session.Pi.Path())
	}
	return history.DeleteExact(session)
}
