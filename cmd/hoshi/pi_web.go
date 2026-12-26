package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/store"
)

// Pi stores sessions in a directory derived from the cwd's sanitized path.
// Keep this helper for tests and known-project direct lookup.
func piProjectRoot(home, cwd string) string {
	return pisession.DefaultDir(cwd, filepath.Join(home, ".pi", "agent"))
}

type piSessionHeader struct {
	Type string `json:"type"`
	CWD  string `json:"cwd"`
}

func readPiSessionUpdated(path string, modTime time.Time) string {
	file, err := os.Open(path)
	if err != nil {
		return modTime.UTC().Format(time.RFC3339Nano)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), 16<<20)
	latest := ""
	for scanner.Scan() {
		var entry struct {
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(scanner.Bytes(), &entry) == nil && entry.Timestamp > latest {
			latest = entry.Timestamp
		}
	}
	if latest != "" {
		return latest
	}
	return modTime.UTC().Format(time.RFC3339Nano)
}

func canonicalProjectPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func readPiSessionCWD(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), 64<<10)
	if !scanner.Scan() {
		return ""
	}
	var header piSessionHeader
	if json.Unmarshal(scanner.Bytes(), &header) != nil || header.Type != "session" || header.CWD == "" {
		return ""
	}
	return header.CWD
}

// listPiWebSessions returns cached summaries; transcripts are opened only on demand.
func listPiWebSessions(root string) []store.Session {
	var sessions []store.Session
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry == nil || !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		s, ok := store.ResumeSummary(path)
		if !ok || !s.ExternalPi {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		if filepath.Dir(rel) != "." || strings.HasPrefix(rel, "nested-") {
			rel = "nested-" + base64.RawURLEncoding.EncodeToString([]byte(filepath.ToSlash(rel)))
		}
		s.Empty = len(s.Turns) == 0
		s.ID, s.Turns = "pi-"+rel, nil
		sessions = append(sessions, s)
		return nil
	})
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].Updated > sessions[j].Updated })
	return sessions
}

func listPiSessions(root string) []store.Session { return listPiSessionsForCWD(root, "") }

// listPiSessionsForCWD searches Pi's project session store but trusts the
// session header's cwd, not a guessed folder name. Empty cwd lists all roots.
func listPiSessionsForCWD(root, cwd string) []store.Session {
	want := ""
	if cwd != "" {
		want = canonicalProjectPath(cwd)
	}
	var sessions []store.Session
	_ = filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry == nil || !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return nil
		}
		if want != "" && canonicalProjectPath(readPiSessionCWD(name)) != want {
			return nil
		}
		id := rel
		if filepath.Dir(rel) != "." || strings.HasPrefix(rel, "nested-") {
			id = "nested-" + base64.RawURLEncoding.EncodeToString([]byte(filepath.ToSlash(rel)))
		}
		if session, err := loadPiSession(root, id); err == nil && !store.IsHoshiPiSession(session.Pi) {
			sessions = append(sessions, session)
		}
		return nil
	})
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].Updated > sessions[j].Updated })
	return sessions
}

// listPiResumeSessions uses cached projections rather than reopening each tree.
func listPiResumeSessions(root, cwd string) []store.Session {
	want := canonicalProjectPath(cwd)
	var sessions []store.Session
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry == nil || !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		if canonicalProjectPath(readPiSessionCWD(path)) != want {
			return nil
		}
		s, ok := store.ResumeSummary(path)
		if !ok || !s.ExternalPi {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		id := rel
		if filepath.Dir(rel) != "." || strings.HasPrefix(rel, "nested-") {
			id = "nested-" + base64.RawURLEncoding.EncodeToString([]byte(filepath.ToSlash(rel)))
		}
		s.ID = "pi-" + id
		if stat, err := os.Stat(path); err == nil {
			s.Updated = stat.ModTime().UTC().Format(time.RFC3339Nano)
		}
		sessions = append(sessions, s)
		return nil
	})
	return sessions
}

func currentProjectPiSessions(query string) []store.Session {
	return currentProjectPiSessionsMode(query, false)
}
func currentProjectPiSessionsMode(query string, summary bool) []store.Session {
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}
	var sessions []store.Session
	seen := make(map[string]bool)
	for _, root := range piSessionRoots(cwd) {
		for _, session := range listPiResumeSessions(root, cwd) {
			if !summary && session.ListPath != "" {
				if full, ok := store.ResumeProjection(session.ListPath); ok {
					full.ID, full.Updated = session.ID, session.Updated
					session = full
				}
			}
			if !piSessionMatches(session, query) {
				continue
			}
			key := session.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			sessions = append(sessions, session)
		}
	}
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].Updated > sessions[j].Updated })
	return sessions
}

func piSessionRoots(cwd string) []string {
	root := pisession.SessionsRoot("")
	if override := pisession.ResolveOverride(cwd, "", ""); override != "" && canonicalProjectPath(override) != canonicalProjectPath(root) {
		return []string{override, root}
	}
	return []string{root}
}

func loadPiSession(root, id string) (store.Session, error) {
	rel := id
	if strings.HasPrefix(id, "nested-") {
		decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, "nested-"))
		if err != nil {
			return store.Session{}, os.ErrNotExist
		}
		rel = string(decoded)
		if filepath.Dir(rel) == "." && !strings.HasPrefix(rel, "nested-") {
			return store.Session{}, os.ErrNotExist
		}
	} else if filepath.Base(id) != id {
		return store.Session{}, os.ErrNotExist
	}
	if !fs.ValidPath(rel) || !strings.HasSuffix(rel, ".jsonl") || filepath.IsAbs(rel) || strings.Contains(rel, "\\") {
		return store.Session{}, os.ErrNotExist
	}
	local, err := filepath.Localize(rel)
	if err != nil {
		return store.Session{}, os.ErrNotExist
	}
	path := filepath.Join(root, local)
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return store.Session{}, os.ErrNotExist
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return store.Session{}, os.ErrNotExist
	}
	inside, err := filepath.Rel(resolvedRoot, resolved)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return store.Session{}, os.ErrNotExist
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return store.Session{}, os.ErrNotExist
	}
	session, err := openPiRuntime(resolved)
	if err == nil && store.IsHoshiPiSession(session.Pi) {
		return store.Session{}, os.ErrNotExist
	}
	if err == nil {
		session.ID = "pi-" + id
		session.ExternalPi = true
		session.Updated = readPiSessionUpdated(resolved, info.ModTime())
	}
	return session, err
}
