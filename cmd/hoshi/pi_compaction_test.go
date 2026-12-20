package main

import (
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/pimsg"
	"github.com/iamcheyan/hoshi/internal/store"
)

func TestPiConversationPreservesExplicitCompactionSettings(t *testing.T) {
	reserve, recent := 1200, 2400
	settings := store.PiRunSettings{}
	settings.Compaction.ReserveTokens = &reserve
	settings.Compaction.KeepRecentTokens = &recent
	a := app{cfg: store.Settings{PiRun: settings}}
	got := a.piConversation()
	if got.Settings.Compaction.ReserveTokens != &reserve || got.Settings.Compaction.KeepRecentTokens != &recent {
		t.Fatalf("Pi compaction settings were changed: %+v", got.Settings.Compaction)
	}
}

func TestCompactForceCommand(t *testing.T) {
	history := store.Store{Root: t.TempDir(), PiDir: t.TempDir(), Enabled: true}
	backend := &toolCapableTestBackend{}
	var out strings.Builder
	a := &app{cfg: store.Settings{Provider: "openai"}, history: history, session: history.New("test", "fixture"), backend: backend, out: &out, lang: "en"}
	for _, msg := range []pimsg.Message{
		pimsg.UserMessage("original request", nil, 1),
		{Role: pimsg.RoleAssistant, StopReason: pimsg.StopStop, Content: pimsg.UserMessage("old answer", nil, 2).Content},
		pimsg.UserMessage("current question", nil, 3),
		{Role: pimsg.RoleAssistant, StopReason: pimsg.StopError},
	} {
		if _, err := a.session.Pi.AppendMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	a.command("/compact")
	if len(backend.requests) != 0 || !strings.Contains(out.String(), "compact force") {
		t.Fatalf("missing manual option: %s", out.String())
	}
	for _, bad := range []string{"/compact typo", "/compact force extra"} {
		a.command(bad)
		if len(backend.requests) != 0 {
			t.Fatalf("accepted %s", bad)
		}
	}
	disabled := false
	a.cfg.PiRun.Compaction.Enabled = &disabled
	a.backend = failingBackend{}
	a.command("/compact force")
	if !strings.Contains(out.String(), "request failed") || a.session.Pi.Project().Messages[0].Text() != "original request" {
		t.Fatalf("failed summary changed active context: %s", out.String())
	}
	a.backend = backend
	a.command("/compact force")
	if len(backend.requests) != 1 || !strings.Contains(backend.requests[0].Text, "old answer") || strings.Contains(backend.requests[0].Text, "current question") {
		t.Fatalf("unexpected summary request: %d, output %s", len(backend.requests), out.String())
	}
	got := a.session.Pi.Project().Messages
	if len(got) < 2 || got[0].Role != pimsg.RoleCompactionSummary || got[1].Text() != "current question" {
		t.Fatalf("lost retained user message: %+v", got)
	}
	a.command("/compact force")
	if len(backend.requests) != 1 || !strings.Contains(out.String(), "No earlier") {
		t.Fatalf("repeated force: %s", out.String())
	}
}

func TestCompactForceLegacyHistory(t *testing.T) {
	backend := &toolCapableTestBackend{}
	var out strings.Builder
	a := &app{session: store.Session{ID: strings.Repeat("a", 32), Name: "test", Model: "model", Turns: []store.Turn{{User: "task", Assistant: "done", Status: "complete"}}}, backend: backend, out: &out, lang: "en"}
	a.command("/compact")
	if len(backend.requests) != 0 {
		t.Fatal("unexpected automatic relaxation")
	}
	a.command("/compact force")
	if len(backend.requests) != 1 || a.session.ContextStart != 1 {
		t.Fatalf("force did not compact a completed turn: %s", out.String())
	}
}
