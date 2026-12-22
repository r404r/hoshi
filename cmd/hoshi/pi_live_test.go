package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/terminal"

	"github.com/iamcheyan/hoshi/internal/store"
)

func TestExternalPiRejectsPromptAndCanFork(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "external.jsonl")
	source := []byte("{\"type\":\"session\",\"version\":3,\"id\":\"external\"}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"first\"}}\n")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.OpenPiPath(path)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{session: s, history: store.Store{Enabled: true, PiDir: filepath.Join(root, "owned")}, out: io.Discard, printErrors: io.Discard}
	a.dispatch([]terminal.Part{{Text: "do not send"}})
	if !a.requestFailed {
		t.Fatal("external prompt accepted")
	}
	if err := a.preparePiSession(); err == nil {
		t.Fatal("external preparation accepted")
	}
	fork, err := a.history.ForkPiBranch(a.session, a.session.Pi.LeafID())
	if err != nil {
		t.Fatal(err)
	}
	if fork.ExternalPi || fork.Pi == nil || fork.Pi.Path() == path {
		t.Fatal("fork is not independent")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(source) {
		t.Fatal("source changed")
	}
}
func TestExternalPiCommandPolicyAllowsUIAndBlocksSessionMutation(t *testing.T) {
	withTheme(t, "default")
	root := t.TempDir()
	path := filepath.Join(root, "external.jsonl")
	source := []byte("{\"type\":\"session\",\"version\":3,\"id\":\"external\"}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"first\"}}\n")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.OpenPiPath(path)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	prefs := store.Store{Root: filepath.Join(root, "prefs"), Enabled: true}
	a := &app{
		cfg:         store.Settings{Theme: "default", Provider: "openai"},
		prefs:       prefs,
		history:     store.Store{Root: filepath.Join(root, "history"), Enabled: true, PiDir: filepath.Join(root, "owned")},
		session:     s,
		out:         &out,
		printErrors: &out,
		lang:        "en",
	}
	if !a.command("/theme blue") {
		t.Fatal("theme command exited")
	}
	if a.cfg.Theme != "blue" {
		t.Fatalf("theme = %q", a.cfg.Theme)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !a.command("/model replacement-model") {
		t.Fatal("model command exited")
	}
	if a.cfg.Model != "replacement-model" {
		t.Fatalf("default model = %q, want replacement-model", a.cfg.Model)
	}
	if a.session.Model == "replacement-model" {
		t.Fatal("external Pi session model was mutated")
	}
	if !a.command("/set relativenumber") || !a.cfg.RelativeNumber {
		t.Fatal("relative line number setting was blocked in external Pi session")
	}
	out.Reset()
	if !a.command("/compact") {
		t.Fatal("blocked compact command exited")
	}
	if !strings.Contains(out.String(), "read-only") {
		t.Fatalf("missing read-only guidance for /compact: %q", out.String())
	}
	out.Reset()
	if !a.command("/name renamed") {
		t.Fatal("blocked rename command exited")
	}
	if !strings.Contains(out.String(), "read-only") {
		t.Fatalf("missing read-only guidance for /name: %q", out.String())
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("commands modified external Pi source")
	}
}

func TestExternalPiCommandPolicyClassification(t *testing.T) {
	for _, command := range []string{"/theme", "/clean", "/resume", "/history", "/settings", "/fork", "/tree", "/model", "/set", "/eco", "/quit"} {
		if !externalPiCommandAllowed(command) {
			t.Errorf("%s should be allowed", command)
		}
	}
	for _, command := range []string{"/name", "/compact", "/editor", "/image"} {
		if externalPiCommandAllowed(command) {
			t.Errorf("%s should be blocked", command)
		}
	}
}

func TestExternalPiRefreshReadsAppendedMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	initial := "{\"type\":\"session\",\"version\":3,\"id\":\"external\"}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"first\"}}\n"
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.OpenPiPath(path)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{session: s}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("{\"type\":\"message\",\"id\":\"a\",\"parentId\":\"u\",\"message\":{\"role\":\"assistant\",\"content\":\"later\"}}\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	a.refreshExternalPi()
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("refresh modified source")
	}
	if len(a.session.Turns) != 1 || a.session.Turns[0].Assistant != "later" {
		t.Fatalf("refresh: %+v", a.session.Turns)
	}
}
