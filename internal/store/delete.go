package store

import (
	"errors"
	"os"
	"path/filepath"

	pisession "github.com/iamcheyan/hoshi/internal/session"
)

// DeleteCacheError reports that the session was deleted but subsequent cache or
// legacy session directory cleanup failed. Callers must treat deletion as successful.
type DeleteCacheError struct {
	Err             error
	legacyDirectory bool
}

func (e *DeleteCacheError) Error() string {
	if e.legacyDirectory {
		return "session deleted, but session directory cleanup failed: " + e.Err.Error()
	}
	return "session deleted, but cache cleanup failed: " + e.Err.Error()
}
func (e *DeleteCacheError) Unwrap() error { return e.Err }

// DeleteExact deletes the selected session by its full ID and, for Pi sessions,
// its exact ListPath or manager path. The selected path must be directly inside PiDir.
// On Unix, a non-cooperating process with directory write access can replace
// the entry between the final identity check and unlink; advisory locks do not
// protect against that race.
// Legacy selections may specify HistoryRoot, which must match Root.
func (s Store) DeleteExact(selected Session) error {
	if !s.Enabled {
		return errors.New("history is disabled")
	}
	if s.PiDir == "" {
		if !validID(selected.ID) {
			return errors.New("invalid full session ID")
		}
		if selected.HistoryRoot != "" {
			a, err := filepath.Abs(s.Root)
			if err != nil {
				return err
			}
			b, err := filepath.Abs(selected.HistoryRoot)
			if err != nil {
				return err
			}
			if a != b {
				return errors.New("session is outside the selected root")
			}
		}
		return s.Delete(selected.ID)
	}
	path := selected.ListPath
	if selected.Pi != nil {
		if path != "" && filepath.Clean(path) != filepath.Clean(selected.Pi.Path()) {
			return errors.New("conflicting session paths")
		}
		path = selected.Pi.Path()
	}
	resumeCacheMu.Lock()
	defer resumeCacheMu.Unlock()
	if err := pisession.DeleteExact(s.PiDir, path, selected.ID, piOwnerType); err != nil {
		return err
	}
	if cache := resumeCachePath(path); cache != "" {
		if err := os.Remove(cache); err != nil && !errors.Is(err, os.ErrNotExist) {
			return &DeleteCacheError{Err: err}
		}
	}
	return nil
}

// DeleteExternalPi removes a read-only Pi Agent session file from a managed Pi root.
func (s Store) DeleteExternalPi(selected Session) error {
	if !s.Enabled {
		return errors.New("history is disabled")
	}
	if s.PiDir == "" {
		return errors.New("Pi history is unavailable")
	}
	path := selected.ListPath
	if selected.Pi != nil {
		if path != "" && filepath.Clean(path) != filepath.Clean(selected.Pi.Path()) {
			return errors.New("conflicting session paths")
		}
		path = selected.Pi.Path()
	}
	if path == "" {
		return errors.New("missing session path")
	}
	resumeCacheMu.Lock()
	defer resumeCacheMu.Unlock()
	if err := pisession.DeletePiAgent(s.PiDir, path, selected.ID); err != nil {
		return err
	}
	if cache := resumeCachePath(path); cache != "" {
		if err := os.Remove(cache); err != nil && !errors.Is(err, os.ErrNotExist) {
			return &DeleteCacheError{Err: err}
		}
	}
	return nil
}
