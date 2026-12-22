package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestTurnSummaryIsFlushLeftAndIncludesPerTurnMetrics(t *testing.T) {
	turn := store.Turn{
		Status: "complete", Elapsed: 60400 * time.Millisecond,
		Usage:      &chat.Usage{InputTokens: 78000, OutputTokens: 1836, CacheReadTokens: 634000},
		ToolRounds: []store.ToolRound{{Calls: make([]store.ToolCallTrace, 8)}},
	}
	got := liveTurnSummary(turn)
	if got != "60.4s · ↑78k ↓1.8k" {
		t.Fatal(got)
	}
}

func TestEndsWithBlankLine(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"answer\n", false}, {"answer\n\n", true}, {"answer\n \x1b[0m\n", true}, {"answer", false}, {"", false},
	} {
		if got := endsWithBlankLine(tc.text); got != tc.want {
			t.Errorf("%q: got %v", tc.text, got)
		}
	}
}
func TestTurnSummaryLineStartsAtThirdColumn(t *testing.T) {
	if got := turnSummaryLine("21.3s · ↑86k ↓889"); got != "\uf017 21.3s · ↑86k ↓889" {
		t.Fatalf("summary alignment: %q", got)
	}
}
func TestHistoryTurnSummaryCompact(t *testing.T) {
	turn := store.Turn{Timestamp: "2026-12-13T02:28:38Z", Model: "local-model", Status: "complete", Elapsed: 3700 * time.Millisecond}
	if got := historyTurnSummary(5, turn); got != "#5 · 3.7s" {
		t.Fatal(got)
	}
	turn.Status = "interrupted"
	if got := historyTurnSummary(5, turn); got != "#5 · interrupted · 3.7s" {
		t.Fatal(got)
	}
}

func TestImageStatusUsesSinglePictureIcon(t *testing.T) {
	var out bytes.Buffer
	a := app{out: &out}
	a.imageStatus("画像を添付：example.png (1238×234 · 54.6 KiB)")
	if got, want := out.String(), " 画像を添付：example.png (1238×234 · 54.6 KiB)\n"; got != want {
		t.Fatalf("image status = %q, want %q", got, want)
	}
}

func TestApplicationErrorsUseSharedLeftAlignedMarker(t *testing.T) {
	var out bytes.Buffer
	a := app{out: &out, lang: "zh"}
	a.problem(errors.New("context canceled"))
	if got, want := strings.TrimSpace(out.String()), "▸ 错误：context canceled"; got != want {
		t.Fatalf("error notice = %q, want %q", got, want)
	}
}

func TestHistoryPromptCollapsesAttachedFileContent(t *testing.T) {
	prompt := "please read this\n<file path=\"docs/long name.md\">\nprivate file contents\nwith multiple lines\n</file>\nthanks"
	want := "please read this\n[@long name.md]\nthanks"
	if got := historyPrompt(prompt); got != want {
		t.Fatalf("historyPrompt() = %q, want %q", got, want)
	}
}

func TestShowTurnsUsesCompactFileLabelAndKeepsStoredPrompt(t *testing.T) {
	user := "question\n<file path=\"README.md\">\nvery long file body\n</file>"
	var out bytes.Buffer
	a := app{session: store.Session{Turns: []store.Turn{{User: user, Assistant: "answer", Status: "complete"}}}, out: &out, lang: "en"}
	a.showTurns(0)
	if got := out.String(); !strings.Contains(got, "[@README.md]") || !strings.Contains(got, "✦ answer") || strings.Contains(got, "very long file body") {
		t.Fatalf("unexpected transcript output: %q", got)
	}
	if a.session.Turns[0].User != user {
		t.Fatal("displaying transcript changed the stored prompt")
	}
}

func TestHistoryAndQueuedPromptsRetainRolesAcrossThemeChanges(t *testing.T) {
	defer theme.SetTheme(theme.Current())
	pal := theme.Current()
	pal.UserMessage = "31"
	theme.SetTheme(pal)
	window := terminal.NewChatWindow(io.Discard, func() (int, int, int) { return 100, 1, 30 })
	a := app{out: window, chatWindow: window, color: true, session: store.Session{Turns: []store.Turn{{User: "history\ncontinuation", Assistant: "answer"}}}}
	a.writeTurns(window, 0, true, func(string) {}, func(string) string { return "\x1b[35m  answer\x1b[0m\n" })
	a.echoSupplement("queued\ncontinuation")
	pal.UserMessage = "32"
	theme.SetTheme(pal)
	got := window.Transcript(100)
	for _, want := range []string{"\x1b[32mhistory", "\x1b[32mcontinuation", "\x1b[32mqueued", "\x1b[35manswer"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}

type historyFrameCounter int

func (n *historyFrameCounter) Write(p []byte) (int, error) {
	*n++
	return len(p), nil
}

func historyReplayFixture(out io.Writer, turns int) *app {
	window := terminal.NewChatWindow(out, func() (int, int, int) { return 100, 2, 30 })
	a := app{out: window, chatWindow: window, lang: "en"}
	for i := range turns {
		a.session.Turns = append(a.session.Turns, store.Turn{
			User: "old-question", Assistant: strings.Repeat("historical answer with a little text\n", 4),
			Status: "complete",
		})
		if i == turns-1 {
			a.session.Turns[i].Assistant = "latest-answer"
			a.session.Turns[i].ToolRounds = []store.ToolRound{{Calls: []store.ToolCallTrace{{ID: "test", Name: "read", Arguments: `{"path":"fixture.txt"}`, Result: "file contents"}}}}
		}
	}
	return &a
}

func TestHistoryReplayPaintsOnceAndKeepsTranscript(t *testing.T) {
	var frames historyFrameCounter
	a := historyReplayFixture(&frames, 60)
	a.showRestoredSession()
	if frames != 1 {
		t.Fatalf("historical replay painted %d frames, want 1", frames)
	}
	if got := a.chatWindow.Transcript(100); !strings.Contains(got, "old-question") || !strings.Contains(got, "latest-answer") || !strings.Contains(got, "fixture.txt") {
		t.Fatalf("restored transcript is incomplete")
	} else if strings.Contains(got, "Transcript") {
		t.Fatalf("restored transcript contains a redundant heading: %q", got)
	}
	if got := strings.Join(a.chatWindow.ScreenRows(), "\n"); !strings.Contains(got, "latest-answer") {
		t.Fatal("restored viewport did not start at the latest reply")
	}
}

func BenchmarkHistoryReplay(b *testing.B) {
	a := historyReplayFixture(io.Discard, 300)
	a.markdown = newReplyRenderer(100)
	for b.Loop() {
		a.chatWindow.Reset()
		a.showRestoredSession()
	}
}

func TestBrowseTranscriptMarksAssistantReply(t *testing.T) {
	a := app{session: store.Session{Turns: []store.Turn{{User: "question", Assistant: "answer", Status: "complete"}}}, lang: "en"}
	if got := a.browseTranscript(80); !strings.Contains(got, "✦ answer") {
		t.Fatalf("reader transcript did not mark assistant reply: %q", got)
	}
}
