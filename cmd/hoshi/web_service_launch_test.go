package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/iamcheyan/hoshi/internal/store"
)

func TestPublicWebFlagsAreRemoved(t *testing.T) {
	var out, errOut bytes.Buffer
	if got := run([]string{"--web"}, nil, &out, &errOut); got != 2 {
		t.Fatalf("run(--web) = %d, want 2", got)
	}
	if bytes.Contains(errOut.Bytes(), []byte("start the local browser chat service")) {
		t.Fatal("public web flag is still registered")
	}
}

func TestWebServiceStatusRequiresOwnedProcess(t *testing.T) {
	stateDir := t.TempDir()
	cfg := store.Settings{StateDir: stateDir, WebAddr: "127.0.0.1:8765"}
	if err := os.WriteFile(filepath.Join(stateDir, "web-service.json"), []byte(`{"pid":1,"address":"127.0.0.1:8765"}
`), 0600); err != nil {
		t.Fatal(err)
	}
	a := &app{cfg: cfg}
	if got := a.webServiceStatus(); got != "Web service: stopped · http://127.0.0.1:8765/" {
		t.Fatalf("stale service status = %q", got)
	}
}

func TestPiQualifiedModelAndWebServiceBackendResolution(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	hoshiDir := filepath.Join(configHome, "hoshi")
	if err := os.MkdirAll(hoshiDir, 0700); err != nil {
		t.Fatal(err)
	}
	registry := `{"providers":{"splash-local":{"api":"openai-completions","baseUrl":"http://127.0.0.1:8002/v1","apiKey":"local","models":[{"id":"mlx-community/Qwen4-35B-A3B-6bit","contextWindow":524288,"maxTokens":32768}]},"magpie":{"api":"openai-completions","baseUrl":"https://api.example.com/v1","apiKey":"test","models":[{"id":"codex/gpt-6-sol","contextWindow":200000,"maxTokens":16384}]}}}`
	if err := os.WriteFile(filepath.Join(hoshiDir, "models.json"), []byte(registry), 0600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"--model", "splash-local/mlx-community/Qwen4-35B-A3B-6bit", "--current-model"}, nil, &out, &errOut); code != 0 || out.String() != "mlx-community/Qwen4-35B-A3B-6bit\n" {
		t.Fatalf("qualified --model = code %d out=%q err=%q", code, out.String(), errOut.String())
	}
	// Even when PiProvider is empty (stale runtime-preferences.json), bare model ID must resolve to splash-local instead of hitting stale port 8004!
	cfg := store.Settings{Provider: "openai", PiProvider: "", Endpoint: "http://127.0.0.1:8004/v1/chat/completions", StateDir: t.TempDir()}
	resolved, backend, err := webServiceBackendForModel(cfg, "mlx-community/Qwen4-35B-A3B-6bit")
	if err != nil || backend == nil || resolved.Endpoint != "http://127.0.0.1:8002/v1/chat/completions" || resolved.PiProvider != "splash-local" {
		t.Fatalf("webServiceBackendForModel = provider=%q endpoint=%q backend=%v err=%v", resolved.PiProvider, resolved.Endpoint, backend, err)
	}
	prefs := store.Store{Root: cfg.StateDir, Enabled: true}
	mgr := newWebModelManager(resolved, prefs, backend, "mlx-community/Qwen4-35B-A3B-6bit", nil)
	entries, err := mgr.ListCatalog(context.Background())
	if err != nil || len(entries) < 2 {
		t.Fatalf("ListCatalog = %+v %v", entries, err)
	}
	var qwenEntryKey, qwenFavKey string
	for _, e := range entries {
		if e.ID == "mlx-community/Qwen4-35B-A3B-6bit" && e.Provider == "splash-local" {
			qwenEntryKey, qwenFavKey = e.Key, e.FavoriteKey
			if !e.Local || e.ContextWindow != 524288 || e.MaxTokens != 32768 {
				t.Fatalf("unexpected splash-local entry: %+v", e)
			}
		}
	}
	if qwenEntryKey == "" || qwenFavKey == "" {
		t.Fatalf("splash-local entry missing from catalog: %+v", entries)
	}
	if err := mgr.ToggleFavorite(qwenFavKey, true); err != nil {
		t.Fatalf("ToggleFavorite: %v", err)
	}
	rp, err := prefs.RuntimePreferences()
	if err != nil || len(rp.FavoriteModels) != 1 || rp.FavoriteModels[0] != qwenFavKey {
		t.Fatalf("favorite not persisted to shared RuntimePreferences: %+v %v", rp.FavoriteModels, err)
	}
	res, err := mgr.ResolveModel(context.Background(), "codex/gpt-6-sol", "pi:magpie:codex/gpt-6-sol")
	if err != nil || res.Provider != "magpie" || res.ContextWindow != 200000 || res.Backend == nil {
		t.Fatalf("ResolveModel(magpie) = %+v %v", res, err)
	}
}
