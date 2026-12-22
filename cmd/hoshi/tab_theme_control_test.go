package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestTabRelativeNumberPersistsAndAppearsInSnapshot(t *testing.T) {
	prefs := store.Store{Root: t.TempDir(), Enabled: true}
	c := &tabController{
		sourceApp:    &app{prefs: prefs},
		themeVersion: 1,
		themeName:    "default",
	}
	if !c.setTabRelativeNumber(true) {
		t.Fatal("failed to persist relative-number setting")
	}
	response := httptest.NewRecorder()
	c.writeTabTheme(response)
	var snapshot tabThemeSnapshot
	if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if !snapshot.RelativeNumber || snapshot.Version != 2 {
		t.Fatalf("snapshot=%+v, want relative numbers enabled at version 2", snapshot)
	}
	saved, err := prefs.RuntimePreferences()
	if err != nil || saved.RelativeNumber == nil || !*saved.RelativeNumber {
		t.Fatalf("persisted relative-number preference=%+v, err=%v", saved.RelativeNumber, err)
	}
}

func TestTabThemeControlRetriesAndNeverRebroadcasts(t *testing.T) {
	old := theme.Current()
	defer theme.SetTheme(old)
	theme.Set("default")
	var calls atomic.Int32
	var version atomic.Uint64
	version.Store(2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/theme" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected control request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		name := "blue"
		if version.Load() == 3 {
			name = "default"
		}
		_ = json.NewEncoder(w).Encode(tabThemeSnapshot{Version: version.Load(), Name: name, RelativeNumber: version.Load() == 2})
	}))
	defer server.Close()
	t.Setenv("HOSHI_TAB_ENDPOINT", strings.TrimPrefix(server.URL, "http://"))
	t.Setenv("HOSHI_TAB_TOKEN", "test-token")
	t.Setenv("HOSHI_TAB_ID", "test-tab")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := startTabThemeReceiver(ctx)
	a := &app{editor: &terminal.Editor{}}
	apply := func(want string, relative bool) {
		t.Helper()
		until := time.Now().Add(3 * time.Second)
		for time.Now().Before(until) {
			r.apply(a)
			if theme.Current().Name == want && a.cfg.Theme == want && a.cfg.RelativeNumber == relative && a.editor.RelativeLineNumbers == relative {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("theme not updated to %s", want)
	}
	apply("blue", true)
	version.Store(3)
	apply("default", false)
	if calls.Load() < 3 {
		t.Fatalf("polls = %d", calls.Load())
	}
}
