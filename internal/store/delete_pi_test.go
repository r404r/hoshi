//go:build windows || linux || darwin

package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/testutil"
)

func TestDeleteExactCacheCleanupFailure(t *testing.T) {
	testutil.CacheDir(t)
	history := Store{Enabled: true, PiDir: t.TempDir()}
	session := history.New("target", "model")
	if err := history.State(&session); err != nil {
		t.Fatal(err)
	}
	if err := session.Pi.SaveEmpty(); err != nil {
		t.Fatal(err)
	}
	path := session.Pi.Path()
	cache := resumeCachePath(path)
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "block"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	err := history.DeleteExact(session)
	var warning *DeleteCacheError
	if !errors.As(err, &warning) {
		t.Fatalf("expected partial success, got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session not deleted: %v", err)
	}
}

func TestDeleteExactPiSelection(t *testing.T) {
	testutil.CacheDir(t)
	root := t.TempDir()
	s := Store{Enabled: true, PiDir: root}
	makeSession := func(path, id string, owned bool) *pisession.Manager {
		t.Helper()
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		m, err := pisession.CreateAt(path, cwd, root)
		if err != nil {
			t.Fatal(err)
		}
		// CreateAt generates the header; use its actual ID for the selection.
		_ = id
		if owned {
			if _, err = m.AppendCustom(piOwnerType, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err = m.SaveEmpty(); err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := makeSession(filepath.Join(root, "one.jsonl"), "", true)
	data, err := os.ReadFile(first.Path())
	if err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(root, "two.jsonl")
	if err = os.WriteFile(second, data, 0600); err != nil {
		t.Fatal(err)
	}
	external := makeSession(filepath.Join(root, "external.jsonl"), "", false)
	if _, ok := ResumeProjection(first.Path()); !ok {
		t.Fatal("cache projection failed")
	}
	cache := resumeCachePath(first.Path())
	if _, err := os.Stat(cache); err != nil {
		t.Fatal(err)
	}
	for _, sel := range []Session{
		{ID: first.ID(), ListPath: filepath.Join(t.TempDir(), "outside.jsonl")},
		{ID: "wrong", ListPath: first.Path()},
		{ID: external.ID(), ListPath: external.Path()},
		{ID: first.ID(), ListPath: first.Path(), ExternalPi: true},
	} {
		if err := s.DeleteExact(sel); err == nil {
			t.Fatalf("accepted unsafe selection %+v", sel)
		}
	}
	link := filepath.Join(root, "link.jsonl")
	t.Run("symlink", func(t *testing.T) {
		testutil.CheckSymlink(t, os.Symlink(first.Path(), link))
		if err := s.DeleteExact(Session{ID: first.ID(), ListPath: link}); err == nil {
			t.Fatal("accepted symlink")
		}
	})
	if err := s.Delete(first.ID()); err == nil {
		t.Fatal("prefix deletion accepted duplicate IDs")
	}
	if err := s.DeleteExact(Session{ID: first.ID(), ListPath: first.Path()}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first.Path()); !os.IsNotExist(err) {
		t.Fatalf("selected file still exists: %v", err)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatalf("cache still exists: %v", err)
	}
	if _, err := os.Stat(second); err != nil {
		t.Fatalf("duplicate ID removed: %v", err)
	}
	if _, err := first.AppendCustom("after-delete", nil); err == nil {
		t.Fatal("stale writer succeeded")
	}
}
