package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/testutil"
	"github.com/iamcheyan/hoshi/internal/webchat"
)

func TestDeleteSelectedPiPath(t *testing.T) {
	chdirProject(t)
	dir := t.TempDir()
	history := store.Store{PiDir: dir, Enabled: true}
	s := newScopedPiSession(t, history)
	original := s.Pi.Path()
	data, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := filepath.Join(dir, "duplicate.jsonl")
	if err := os.WriteFile(duplicate, data, 0600); err != nil {
		t.Fatal(err)
	}
	a := &app{history: history}
	selected := store.Session{ID: s.ID, ListPath: duplicate}
	if _, ok := store.ResumeProjection(duplicate); !ok {
		t.Fatal("cache projection failed")
	}
	if err := a.deleteSelectedSession(selected); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(duplicate); !os.IsNotExist(err) {
		t.Fatalf("selected file remains: %v", err)
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatalf("other file removed: %v", err)
	}
	if _, ok := store.ResumeProjection(duplicate); ok {
		t.Fatal("deleted session still resolves from cache")
	}
	if err := a.deleteSelectedSession(selected); err == nil {
		t.Fatal("missing file should fail")
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.deleteSelectedSession(store.Session{ID: s.ID, ListPath: outside}); err == nil {
		t.Fatal("outside file accepted")
	}
	if err := a.deleteSelectedSession(store.Session{ID: s.ID, ListPath: original, ExternalPi: true}); err == nil {
		t.Fatal("external Pi accepted")
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteCurrentSessionCacheWarning(t *testing.T) {
	cwd := chdirProject(t)
	cacheRoot := testutil.CacheDir(t)
	history := store.Store{PiDir: t.TempDir(), Enabled: true}
	s := newScopedPiSession(t, history)
	path := s.Pi.Path()
	sum := sha256.Sum256([]byte(path))
	cache := filepath.Join(cacheRoot, "hoshi", "resume-v1", hex.EncodeToString(sum[:])+".json")
	if _, ok := store.ResumeProjection(path); !ok {
		t.Fatal("projection failed")
	}
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "block"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	s.Cwd = cwd
	var out bytes.Buffer
	a := &app{history: history, session: s, out: &out}
	a.command("/delete " + s.ID)
	if a.session.ID == s.ID || a.session.ID == "" || !strings.Contains(out.String(), "cache cleanup failed") {
		t.Fatalf("partial success not handled: session %q, output %q", a.session.ID, out.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("session not deleted: %v", err)
	}
}

func TestDeleteCurrentSessionCreatesNew(t *testing.T) {
	cwd := chdirProject(t)
	history := store.Store{Root: filepath.Join(t.TempDir(), "history"), Enabled: true}
	s := newScopedSession(t, history, "current", cwd)
	var out bytes.Buffer
	a := &app{history: history, session: s, out: &out}
	a.command("/delete " + s.ID)
	if a.session.ID == s.ID || a.session.ID == "" {
		t.Fatalf("current session not replaced: %q; output %s", a.session.ID, out.String())
	}
	if _, err := history.Load(s.ID); err == nil {
		t.Fatal("old session still exists")
	}
}

func TestExternalPiDeleteAfterSelection(t *testing.T) {
	testutil.CacheDir(t)
	root := t.TempDir()
	path := filepath.Join(root, "topic.jsonl")
	write := func(id string) []byte {
		t.Helper()
		data := []byte(`{"type":"session","id":"` + id + `","version":3}` + "\n")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return data
	}
	write("selected")
	selected := store.Session{ID: "pi-topic.jsonl", ExternalPi: true, ListPath: path}
	// A different session now occupies the path shown in the picker.
	replacement := write("replacement")
	a := &app{history: store.Store{Enabled: true, PiDir: t.TempDir()}}
	if err := a.deleteSelectedSession(selected); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("external selection: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, replacement) {
		t.Fatalf("replacement changed: %v", err)
	}
}

func TestExternalPiDeleteDuplicateWebKeys(t *testing.T) {
	testutil.CacheDir(t)
	roots := []string{t.TempDir(), t.TempDir()}
	const name = "topic.jsonl"
	originals := map[string][]byte{}
	for i, root := range roots {
		path := filepath.Join(root, name)
		data := []byte(fmt.Sprintf(`{"type":"session","id":"fixture-%d","version":3}`+"\n", i))
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		originals[path] = data
		if rows := listPiWebSessions(root); len(rows) != 1 || rows[0].ID != "pi-"+name {
			t.Fatalf("unexpected rows: %+v", rows)
		}
	}
	loads := 0
	server := &webchat.Server{History: store.Store{Root: t.TempDir(), Enabled: true}, PiSessionsEnabled: true, LoadPiSession: func(id string) (store.Session, error) {
		loads++
		for _, root := range roots {
			if s, err := loadPiSession(root, id); err == nil {
				return s, nil
			}
		}
		return store.Session{}, os.ErrNotExist
	}}
	h := server.Handler()
	request := func(method string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "http://localhost/api/sessions/pi-"+name, nil))
		if w.Code != want {
			t.Errorf("%s: got %d want %d", method, w.Code, want)
		}
	}
	request(http.MethodGet, http.StatusOK)
	request(http.MethodDelete, http.StatusForbidden)
	if loads != 1 {
		t.Errorf("only GET should resolve the ambiguous ID, got %d lookups", loads)
	}
	for path, data := range originals {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			t.Errorf("source changed: %v", err)
		}
	}
}

func TestExternalPiDeleteCommand(t *testing.T) {
	cwd := chdirProject(t)
	root := t.TempDir()
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", root)
	path := filepath.Join(root, "topic.jsonl")
	data := piSessionFixture(cwd)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	a := &app{history: store.Store{Root: t.TempDir(), PiDir: t.TempDir(), Enabled: true}, out: &out}
	rows, err := a.resumeSessionsMode("", false, true)
	if err != nil || len(rows) != 1 || !rows[0].ExternalPi {
		t.Fatalf("resume should still list Pi: %+v %v", rows, err)
	}
	a.command("/delete " + rows[0].ID)
	if !strings.Contains(out.String(), "read-only") {
		t.Fatalf("explicit delete: %q", out.String())
	}
	for _, cmd := range []string{"/delete", "/delete --all"} {
		out.Reset()
		a.command(cmd)
		if !strings.Contains(out.String(), a.tr("没有匹配会话。", "No matching sessions.", "該当する会話はありません。")) {
			t.Fatalf("%s picker: %q", cmd, out.String())
		}
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("source changed: %v", err)
	}
}
