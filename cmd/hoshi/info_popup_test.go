package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/terminal"
)

func TestInfoPopupIsolated(t *testing.T) {
	var live strings.Builder
	a := &app{lang: "en", out: &live, printErrors: &live, color: true, busyGenerating: true, editor: &terminal.Editor{MenuCommand: "/original"}}
	a.cfg.StateDir = t.TempDir()
	a.session.Name = "Example"
	a.queued = []queuedMessage{{Text: "pending", FollowUp: true}}
	for msg, want := range map[string]string{
		" /SESSION ": "Example", "/config": "Harness:", "/tokens": "Session tokens", "/help": "Ctrl+C", "/queue": "pending", "/web status": "Web service:", "/changes": "No write/edit records",
	} {
		title, items := a.infoPopup(msg)
		var rows []string
		for _, item := range items {
			if strings.TrimSpace(item.Label) == "" || strings.ContainsAny(item.Label, "\x1b\r\n") {
				t.Errorf("%s: bad row %q", msg, item.Label)
			}
			rows = append(rows, item.Label)
		}
		if title == "" || !strings.Contains(strings.Join(rows, "\n"), want) {
			t.Errorf("%s: missing title or %q", msg, want)
		}
	}
	if live.Len() != 0 || a.editor.MenuCommand != "/original" || len(a.queued) != 1 || !a.queued[0].FollowUp {
		t.Fatal("popup changed live state")
	}
}

func TestInfoPopupFallthrough(t *testing.T) {
	a := &app{}
	for _, msg := range []string{"", "hello", `/help "`, "/help extra", "/session x", "/config set", "/queue restore", "/queue clear", "/web", "/web start", "/mcp enable x", "/mcp list x", "/changes x", "/model", "/settings"} {
		if _, items := a.infoPopup(msg); items != nil {
			t.Errorf("unexpected popup for %q", msg)
		}
	}
}

func TestInfoPopupMCPConfigOnly(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA", "PI_CODING_AGENT_DIR"} {
		t.Setenv(key, dir)
	}
	t.Setenv("HOSHI_TRUST_PROJECT_MCP", "0")
	path, err := mcpConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"demo":{"command":"not-for-display","enabled":false}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	a := &app{lang: "en"}
	_, items := a.infoPopup("/mcp list")
	if len(items) != 1 || !strings.Contains(items[0].Label, "demo") || strings.Contains(items[0].Label, "not-for-display") {
		t.Fatal("want configured server name without command")
	}
}
