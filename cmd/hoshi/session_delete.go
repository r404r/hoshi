package main

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/iamcheyan/hoshi/internal/store"
)

func sessionFile(s store.Session) string {
	if s.ListPath != "" {
		return s.ListPath
	}
	if s.Pi != nil {
		return s.Pi.Path()
	}
	return ""
}

func (a *app) sameSessionPath(left, right store.Session) bool {
	lp, rp := sessionFile(left), sessionFile(right)
	if lp != "" || rp != "" {
		return lp != "" && rp != "" && canonicalProjectPath(lp) == canonicalProjectPath(rp)
	}
	return left.ID == right.ID && canonicalProjectPath(a.sessionHistory(left).Root) == canonicalProjectPath(a.sessionHistory(right).Root)
}

func (a *app) deleteSelectedSession(s store.Session) error {
	if s.ExternalPi {
		path := sessionFile(s)
		if path == "" {
			return errors.New("session is outside managed history")
		}
		base := a.defaultHistory().PiDir
		if base == "" {
			return errors.New("session is outside managed history")
		}
		base, err := filepath.Abs(base)
		if err != nil {
			return err
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, path)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			// Fall back to parent-directory containment when PiDir is not an ancestor.
			root := filepath.Dir(path)
			history := a.defaultHistory()
			history.PiDir = root
			if s.Pi == nil {
				opened, openErr := openPiRuntime(path)
				if openErr != nil {
					return openErr
				}
				s = opened
			}
			return history.DeleteExternalPi(store.Session{ID: s.Pi.Header().ID, Pi: s.Pi, ListPath: path, ExternalPi: true})
		}
		history := a.defaultHistory()
		history.PiDir = filepath.Dir(path)
		if s.Pi == nil {
			opened, openErr := openPiRuntime(path)
			if openErr != nil {
				return openErr
			}
			s = opened
		}
		return history.DeleteExternalPi(store.Session{ID: s.Pi.Header().ID, Pi: s.Pi, ListPath: path, ExternalPi: true})
	}
	unlock, err := a.lockSessionEdit(s)
	if err != nil {
		return err
	}
	defer unlock()
	path := sessionFile(s)
	if path == "" {
		return a.sessionHistory(s).DeleteExact(s)
	}
	base := a.defaultHistory().PiDir
	if base == "" {
		return errors.New("session is outside managed history")
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(base, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("session is outside managed history")
	}
	history := a.defaultHistory()
	history.PiDir = filepath.Dir(path)
	return history.DeleteExact(s)
}
