package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/iamcheyan/hoshi/internal/chat"
	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/store"
)

func TestOpenSessionRestoresAndSelfHealsPiCustomProvider(t *testing.T) {
	home := t.TempDir()
	configHome := t.TempDir()
	setTestHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	hoshiDir := filepath.Join(configHome, "hoshi")
	if err := os.MkdirAll(hoshiDir, 0700); err != nil {
		t.Fatal(err)
	}
	modelsJSON := `{"providers":{"tuzi":{"baseUrl":"http://127.0.0.1:18080/v1","apiKey":"test-key","api":"openai-completions","models":[{"id":"gpt-6.1-terra"}]}}}`
	if err := os.WriteFile(filepath.Join(hoshiDir, "models.json"), []byte(modelsJSON), 0600); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	// Create a Hoshi-owned Pi session that originally used tuzi/gpt-6.1-terra
	// and was later poisoned with provider:"openai" on a buggy resume.
	mgr, err := pisession.Create(filepath.Join(root, "sessions"), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.AppendCustom("hoshi_owner", map[string]any{"owner": "hoshi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.AppendModelChange("tuzi", "gpt-6.1-terra"); err != nil {
		t.Fatal(err)
	}

	session := store.PiSessionView(mgr)
	session.ID = mgr.ID()

	a := &app{
		cfg: store.Settings{
			Provider: "openai",
			Endpoint: "http://127.0.0.1:11434/v1/chat/completions",
			Model:    "other-model",
		},
		history: store.Store{Root: filepath.Join(root, "history"), Enabled: true},
		prefs:   store.Store{Root: filepath.Join(root, "prefs"), Enabled: true},
		out:     io.Discard,
		lang:    "en",
	}
	if !a.openSession(session) {
		t.Fatal("openSession failed for Pi custom provider")
	}
	if a.cfg.PiProvider != "tuzi" || a.cfg.Endpoint != "http://127.0.0.1:18080/v1/chat/completions" {
		t.Fatalf("openSession did not restore tuzi backend: piProvider=%q endpoint=%q", a.cfg.PiProvider, a.cfg.Endpoint)
	}

	// Now poison the session with provider:"openai" and verify self-healing.
	if _, err := mgr.AppendModelChange("openai", "gpt-6.1-terra"); err != nil {
		t.Fatal(err)
	}
	poisoned := store.PiSessionView(mgr)
	poisoned.ID = mgr.ID()
	a.cfg.PiProvider = ""
	a.cfg.Endpoint = "http://127.0.0.1:11434/v1/chat/completions"
	if !a.openSession(poisoned) {
		t.Fatal("openSession failed for poisoned session")
	}
	if a.cfg.PiProvider != "tuzi" || a.cfg.Endpoint != "http://127.0.0.1:18080/v1/chat/completions" {
		t.Fatalf("openSession did not self-heal poisoned session: piProvider=%q endpoint=%q", a.cfg.PiProvider, a.cfg.Endpoint)
	}
}

func TestUsePiModelPersistsPiProviderPreference(t *testing.T) {
	root := t.TempDir()
	prefs := store.Store{Root: filepath.Join(root, "prefs"), Enabled: true}
	a := &app{
		cfg:     store.Settings{Provider: "openai", Endpoint: "http://127.0.0.1:11434/v1/chat/completions"},
		history: store.Store{Root: filepath.Join(root, "history"), Enabled: true},
		prefs:   prefs,
		out:     io.Discard,
		lang:    "en",
	}
	m := chat.PiModel{
		Provider: "tuzi",
		ID:       "gpt-6.1-terra",
		API:      "openai-completions",
		Endpoint: "http://127.0.0.1:18080/v1/chat/completions",
	}
	if err := a.usePiModel(m); err != nil {
		t.Fatal(err)
	}
	got, err := prefs.RuntimePreferences()
	if err != nil {
		t.Fatal(err)
	}
	if got.PiProvider != "tuzi" || got.Endpoint != m.Endpoint || got.Provider != "openai" {
		t.Fatalf("persisted prefs = %+v", got)
	}
}

func TestUsePiModelSameProviderKeepsSessionAndSlashModelResolvesPiModel(t *testing.T) {
	home := t.TempDir()
	configHome := t.TempDir()
	setTestHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	hoshiDir := filepath.Join(configHome, "hoshi")
	if err := os.MkdirAll(hoshiDir, 0700); err != nil {
		t.Fatal(err)
	}
	modelsJSON := `{"providers":{"tuzi":{"baseUrl":"http://127.0.0.1:18080/v1","apiKey":"test-key","api":"openai-completions","models":[{"id":"model-a"},{"id":"model-b","api":"anthropic-messages"}]}}}`
	if err := os.WriteFile(filepath.Join(hoshiDir, "models.json"), []byte(modelsJSON), 0600); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	history := store.Store{Root: filepath.Join(root, "state"), Enabled: true}
	sess := history.New("Keep", "model-a")
	a := &app{
		cfg: store.Settings{
			Provider:   "openai",
			PiProvider: "tuzi",
			Endpoint:   "http://127.0.0.1:18080/v1/chat/completions",
			Model:      "model-a",
			StateDir:   filepath.Join(root, "state"),
		},
		session: sess,
		history: history,
		prefs:   store.Store{Root: filepath.Join(root, "prefs"), Enabled: true},
		out:     io.Discard,
		lang:    "en",
	}
	if !a.command("/model tuzi/model-b") {
		t.Fatal("/model exited")
	}
	if a.session.ID != sess.ID {
		t.Fatalf("same-provider Pi model switch replaced active session: %q != %q", a.session.ID, sess.ID)
	}
	if a.session.Model != "model-b" || a.cfg.PiProvider != "tuzi" {
		t.Fatalf("model/provider not updated: model=%q piProvider=%q", a.session.Model, a.cfg.PiProvider)
	}
}
