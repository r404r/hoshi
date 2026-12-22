package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
)

func TestExternalPiTranscriptCleanMode(t *testing.T) {
	window := terminal.NewChatWindow(io.Discard, func() (int, int, int) { return 100, 1, 20 })
	a := &app{lang: "en", chatWindow: window, editor: &terminal.Editor{ReadOnlyToolsExpanded: true}, session: store.Session{ExternalPi: true, Turns: []store.Turn{{ToolRounds: []store.ToolRound{{Calls: []store.ToolCallTrace{{ID: "1", Name: "read", Arguments: `{"path":"fixture.txt"}`, Result: "distinct tool output"}}}}}}}}
	for _, clean := range []bool{true, false, true} {
		window.ToggleFocusedTools()
		text := a.browseTranscript(100)
		if strings.Contains(text, "Tool activity") != clean || strings.Contains(text, "distinct tool output") == clean {
			t.Fatalf("clean=%v: %q", clean, text)
		}
	}
}

func TestExternalPiPendingToolReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pi.jsonl")
	source := `{"type":"session","version":3,"id":"external"}
{"type":"message","id":"u","message":{"role":"user","content":"question"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":[{"type":"toolCall","id":"call","name":"read","arguments":{"path":"fixture.txt"}}],"stopReason":"toolUse"}}
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	session, err := store.OpenPiPath(path)
	if err != nil {
		t.Fatal(err)
	}
	window := terminal.NewChatWindow(io.Discard, func() (int, int, int) { return 100, 1, 20 })
	window.ToggleFocusedTools()
	a := &app{lang: "en", chatWindow: window}
	a.replayActivities(session.Turns[0])
	text := window.Transcript(100)
	if !strings.Contains(text, "running 1") || strings.Contains(text, "✓") {
		t.Fatalf("pending call rendered as completed: %q", text)
	}
	for _, name := range []string{"read", "bash"} {
		window := terminal.NewChatWindow(io.Discard, func() (int, int, int) { return 100, 1, 20 })
		a.chatWindow = window
		turn := session.Turns[0]
		turn.ToolRounds[0].Calls[0].Name = name
		a.replayActivities(turn)
		if text := window.Transcript(100); strings.Contains(text, "✓") {
			t.Errorf("pending %s displayed success in normal mode: %q", name, text)
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"message","id":"r","parentId":"a","message":{"role":"toolResult","toolCallId":"call","content":""}}` + "\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	a.session = session
	a.refreshExternalPi()
	window = terminal.NewChatWindow(io.Discard, func() (int, int, int) { return 100, 1, 20 })
	window.ToggleFocusedTools()
	a.chatWindow = window
	a.replayActivities(a.session.Turns[0])
	text = window.Transcript(100)
	if strings.Contains(text, "running") || !strings.Contains(text, "✓ Tool activity") {
		t.Fatalf("empty returned result not completed: %q", text)
	}
}

func TestExternalPiTranscriptToolExpansion(t *testing.T) {
	e := &terminal.Editor{}
	a := &app{lang: "en", editor: e, session: store.Session{ExternalPi: true, Turns: []store.Turn{{User: "question", Assistant: "answer", ToolRounds: []store.ToolRound{{Calls: []store.ToolCallTrace{{ID: "1", Name: "read", Arguments: `{"path":"fixture.txt"}`, Result: "distinct tool output"}}}}}}}}
	collapsed := a.browseTranscript(100)
	if !strings.Contains(collapsed, "Read / browse") || strings.Contains(collapsed, "distinct tool output") {
		t.Fatalf("collapsed: %q", collapsed)
	}
	e.ReadOnlyToolsExpanded = true
	expanded := a.browseTranscript(100)
	if !strings.Contains(expanded, "fixture.txt") || !strings.Contains(expanded, "distinct tool output") {
		t.Fatalf("expanded: %q", expanded)
	}
}

func TestExternalPiTranscriptPreservesColumnThreeAlignment(t *testing.T) {
	window := terminal.NewChatWindow(io.Discard, func() (int, int, int) { return 40, 1, 20 })
	window.ToggleFocusedTools()
	a := &app{
		lang:       "zh",
		color:      true,
		chatWindow: window,
		markdown:   newReplyRenderer(40),
		editor:     &terminal.Editor{},
		session: store.Session{
			ExternalPi: true,
			Turns: []store.Turn{{
				User:      "这样吧，咱们先清理一下，先让分支和状态回到最新的状态，然后再继续。",
				Assistant: "我已经检查了当前分支和未跟踪的内容，再以最新状态继续整理，不会为了干净而丢掉正在运行的进程。",
				ToolRounds: []store.ToolRound{{
					Calls: []store.ToolCallTrace{{ID: "1", Name: "read", Arguments: `{"path":"fixture.txt"}`, Result: "ok"}},
				}},
			}},
		},
	}
	rows := terminal.TranscriptRows(a.browseTranscript(32), 32)
	sawUserWrap, sawTool, sawReply := false, false, false
	for i, row := range rows {
		plain := strings.TrimRight(row, " ")
		// Strip ANSI via checking visible prefix after removing SGR sequences.
		for strings.Contains(plain, "\x1b[") {
			start := strings.Index(plain, "\x1b[")
			end := strings.IndexByte(plain[start:], 'm')
			if end < 0 {
				break
			}
			plain = plain[:start] + plain[start+end+1:]
		}
		if plain == "" || strings.HasPrefix(plain, "⏱") || strings.HasPrefix(plain, "\uf017") || strings.HasPrefix(plain, "#") || strings.HasPrefix(plain, " ") && strings.Contains(plain, "#1") {
			continue
		}
		if strings.Contains(plain, "Tool activity") {
			sawTool = true
			if strings.Contains(plain, "✦") {
				t.Fatalf("tool activity glued to assistant reply: %q", plain)
			}
		}
		if strings.HasPrefix(plain, "✦ ") {
			sawReply = true
			continue
		}
		if strings.HasPrefix(plain, terminal.PromptPrefix) {
			continue
		}
		if strings.Contains(plain, "支和状态") {
			sawUserWrap = true
		}
		if !strings.HasPrefix(plain, terminal.ChatIndent) {
			t.Fatalf("row %d did not stay aligned at column 3: %q (all rows: %#v)", i, plain, rows)
		}
	}
	if !sawUserWrap || !sawTool || !sawReply {
		t.Fatalf("missing expected sections: userWrap=%v tool=%v reply=%v rows=%#v", sawUserWrap, sawTool, sawReply, rows)
	}
}
