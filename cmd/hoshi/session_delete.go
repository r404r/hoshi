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
		return errors.New("external Pi sessions are read-only")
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
