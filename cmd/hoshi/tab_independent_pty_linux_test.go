//go:build linux

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIndependentTabFrontendsPTY(t *testing.T) {
	requests := make(chan string, 4)
	release := make(chan struct{}, 4)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "fixture body", 400)
			return
		}
		var text string
		for _, m := range body.Messages {
			if m.Role == "user" {
				_ = json.Unmarshal(m.Content, &text)
			}
		}
		requests <- text
		select {
		case <-release:
			draftPTYReply(w, "answer-"+text)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(backend.Close)
	p := newDraftTabPTY(t, backend.URL)
	p.write(filepath.Join(p.dir, "home", ".config", "hoshi", "config.toml"), "[ui]\nlanguage=\"en\"\nfullscreen=true\n")
	start := func(name string, width int, model string) {
		t.Helper()
		p.mustRun("-f", "/dev/null", "new-session", "-d", "-s", name, "-x", strconv.Itoa(width), "-y", "30", "-c", p.work,
			"sh", "-c", `"$@"; rc=$?; if [ "$rc" -ne 0 ]; then sleep 30; fi; exit "$rc"`, "hoshi-test",
			p.binary, "--session-dir", p.sessions, "--harness", "chat", "--provider", "openai",
			"--endpoint", backend.URL+"/v1/chat/completions", "--model", model)
	}
	wait := func(name, text string) string {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		var screen []byte
		for time.Now().Before(deadline) {
			screen, _ = p.run("capture-pane", "-p", "-t", name)
			if strings.Contains(string(screen), text) {
				return string(screen)
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("%s did not display %q:\n%s", name, text, screen)
		return ""
	}
	waitExit := func(name string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
			if _, err := p.run("has-session", "-t", "="+name); err != nil {
				return
			}
		}
		screen, _ := p.run("capture-pane", "-p", "-t", "="+name)
		t.Fatalf("%s did not exit after M-q:\n%s", name, screen)
	}
	start("first", 120, "first-model")
	start("second", 68, "second-model")
	first := wait("first", "first-model")
	second := wait("second", "second-model")
	if strings.Contains(first, "Read-only") || strings.Contains(second, "Read-only") {
		t.Fatal("independent tabs unexpectedly attached as read-only frontends")
	}
	if strings.Contains(first, "second-model") || strings.Contains(second, "first-model") {
		t.Fatal("independent tabs inherited each other's model")
	}
	for name, want := range map[string]string{"first": "120", "second": "68"} {
		got := strings.TrimSpace(p.mustRun("display-message", "-p", "-t", name, "#{window_width}"))
		if got != want {
			t.Fatalf("%s width = %q, want %s", name, got, want)
		}
	}
	for name, prompt := range map[string]string{"first": "first-parallel", "second": "second-parallel"} {
		p.mustRun("send-keys", "-t", name, "i")
		p.mustRun("send-keys", "-t", name, "-l", prompt)
		p.mustRun("send-keys", "-t", name, "Enter")
	}
	got := map[string]bool{}
	for range 2 {
		select {
		case text := <-requests:
			got[text] = true
		case <-time.After(8 * time.Second):
			t.Fatal("timed out waiting for both independent requests")
		}
	}
	if !got["first-parallel"] || !got["second-parallel"] {
		t.Fatalf("unexpected concurrent requests: %#v", got)
	}
	release <- struct{}{}
	release <- struct{}{}
	wait("first", "answer-first-parallel")
	wait("second", "answer-second-parallel")
	p.mustRun("send-keys", "-t", "first", "M-n")
	wait("first", "›")
	if screen := wait("second", "answer-second-parallel"); strings.Contains(strings.SplitN(screen, "\n", 2)[0], "New") {
		t.Fatal("new tab escaped its window")
	}
	p.mustRun("send-keys", "-t", "first", "M-q")
	waitExit("first")
	wait("second", "answer-second-parallel")
	p.mustRun("send-keys", "-t", "second", "M-q")
	// The shell exits only after the host has waited for its tab children.
	// Wait before t.TempDir cleanup so no host is still writing state.
	waitExit("second")
}
