package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/theme"
)

// Re-run a real Hoshi test through the shell tool. Its theme command must
// write to its own temporary preferences, never to the outer tab host.
func TestShellNestedThemeCommand(t *testing.T) {
	old := theme.Current()
	t.Cleanup(func() { theme.SetTheme(old) })
	prefs := store.Store{Root: t.TempDir(), Enabled: true}
	host := &tabController{sourceApp: &app{prefs: prefs}}
	if !host.setTabTheme("kanagawa") {
		t.Fatal("initial theme")
	}
	var events atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		events.Add(1)
		var ev tabEvent
		if json.NewDecoder(r.Body).Decode(&ev) == nil && ev.Action == "theme" {
			host.setTabTheme(ev.Status)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	t.Setenv("HOSHI_TAB_ENDPOINT", strings.TrimPrefix(server.URL, "http://"))
	t.Setenv("HOSHI_TAB_TOKEN", "fixture")
	t.Setenv("HOSHI_TAB_ID", "outer")
	t.Setenv("HOSHI_TAB_CHILD", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSHI_TEST_EXE", exe)
	command := `"$HOSHI_TEST_EXE" -test.run=^TestThemeCommandFallsBackToDefault$`
	if runtime.GOOS == "windows" {
		command = `call "%HOSHI_TEST_EXE%" -test.run=TestThemeCommandFallsBackToDefault`
	}
	_, err = callFullTool(t.Context(), "shell", map[string]string{"command": command})
	saved, readErr := prefs.RuntimePreferences()
	if err != nil || readErr != nil || events.Load() != 0 || saved.Theme != "kanagawa" || theme.Current().Name != "kanagawa" || !tabEnabled() {
		t.Fatalf("child=%v events=%d saved=%q read=%v active=%q parent=%v", err, events.Load(), saved.Theme, readErr, theme.Current().Name, tabEnabled())
	}
}

func TestConcurrentShellEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell syntax")
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("cwd-marker", nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSHI_TAB_TOKEN", "fixture")
	t.Setenv("HOSHI_TEST_KEEP", "value=with=equals")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, err := callFullTool(t.Context(), "shell", map[string]string{"command": `test -z "${HOSHI_TAB_TOKEN+x}" && test "$HOSHI_TEST_KEEP" = value=with=equals && test -f cwd-marker && test -n "$HOME" && test -n "$PATH"`})
			if err != nil || os.Getenv("HOSHI_TAB_TOKEN") != "fixture" {
				t.Errorf("incorrect shell or parent environment: %v", err)
			}
		})
	}
	wg.Wait()
}
