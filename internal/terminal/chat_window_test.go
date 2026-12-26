package terminal

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestEnsureBlankLine(t *testing.T) {
	for _, input := range []string{"answer", "answer\n", "answer\n\n", "answer\n\x1b[0m \n"} {
		var out bytes.Buffer
		v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 20 })
		_, _ = v.Write([]byte(input))
		v.EnsureBlankLine()
		v.EnsureBlankLine()
		_, _ = v.Write([]byte("summary\n"))
		got := ansi.Strip(v.Transcript(80))
		if got != "answer\n\nsummary" && got != "answer\n \nsummary" {
			t.Errorf("input %q: %q", input, got)
		}
	}
}

func TestChatWindowDropsAllLeadingBlankConversationLines(t *testing.T) {
	for _, tc := range []struct {
		name, title, want string
	}{
		{name: "blank title", title: "   ", want: "first message\n\nsecond message"},
		{name: "visible title", title: "Session", want: "Session\n\nfirst message\n\nsecond message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 20 })
			v.Title = func(int) string { return tc.title }
			_, _ = v.Write([]byte("\n\n \nfirst message\n\nsecond message\n"))

			if got := ansi.Strip(v.Transcript(80)); got != tc.want {
				t.Fatalf("leading blank lines should be removed without changing internal spacing: %q", got)
			}
		})
	}
}

func TestSubmittedPromptSeparatedFromAnswer(t *testing.T) {
	for _, tail := range []string{"回答", "回答\n", "回答\n\n", "回答\n\x1b[0m"} {
		var out bytes.Buffer
		v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 20 })
		_, _ = v.Write([]byte(tail))
		v.EnsureBlankLine()
		_, _ = v.Write([]byte(PromptPrefix + "问题\n"))
		got := ansi.Strip(v.Transcript(80))
		if got != "回答\n\n"+PromptPrefix+"问题" {
			t.Errorf("tail %q: %q", tail, got)
		}
	}
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 20 })
	v.EnsureBlankLine()
	_, _ = v.Write([]byte(PromptPrefix + "first\n"))
	if got := ansi.Strip(v.Transcript(80)); got != PromptPrefix+"first" {
		t.Fatalf("leading blank: %q", got)
	}
}

func TestUserPromptUsesCurrentThemeWhenRendered(t *testing.T) {
	defer theme.SetTheme(theme.Current())
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 20 })
	active := theme.Current()
	active.Prompt = "31"
	theme.SetTheme(active)
	_, _ = v.WriteUserMessage([]byte("\x1b[31m" + PromptPrefix + "\x1b[0mfirst\n" + ChatIndent + "second\n"))
	_, _ = v.Write([]byte("\x1b[35m  assistant\x1b[0m\n" + PromptPrefix + "assistant marker\n"))
	active.Prompt = "34"
	active.UserMessage = "32"
	theme.SetTheme(active)
	got := v.Transcript(80)
	rows := strings.Split(got, "\n")
	if len(rows) != 4 || !strings.Contains(rows[0], "\x1b[34m"+PromptPrefix) || strings.Contains(rows[0], "\x1b[31m") || !strings.Contains(rows[0], "\x1b[32mfirst") || !strings.Contains(rows[1], "\x1b[32msecond") || !strings.Contains(rows[2], "\x1b[35massistant") || strings.Contains(rows[3], "\x1b[32m") {
		t.Fatalf("roles or active theme not preserved: %q", got)
	}
	assistant := rows[2]
	active.UserMessage = ""
	theme.SetTheme(active)
	got = v.Transcript(80)
	if strings.Contains(got, "\x1b[32m") || !strings.Contains(got, assistant) {
		t.Fatalf("empty user color retained old style or altered assistant: %q", got)
	}
}

func TestChatWindowHidesDocumentCursorWhenComposerFocused(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 1, 8 })
	_, _ = v.Write([]byte("document"))
	v.SetReading(true)
	v.SaveTranscriptCursor(40, 0, 0)
	out.Reset()
	v.SetReading(false)
	if strings.Contains(out.String(), "\x1b[30;47m") || strings.Contains(out.String(), transcriptHighlightSeq()) {
		t.Fatalf("document cursor or line highlight remained: %q", out.String())
	}
	if row, col, ok := v.TranscriptCursor(40); !ok || row != 0 || col != 0 {
		t.Fatalf("cursor position not retained: %d,%d,%v", row, col, ok)
	}
}
func TestChatWindowAppendsStreamingRowsAndScrollsIndependently(t *testing.T) {
	var out bytes.Buffer
	w, h, top := 80, 5, 2
	v := NewChatWindow(&out, func() (int, int, int) { return w, top, h })
	_, _ = v.Write([]byte("one\ntwo\nthree\n"))
	out.Reset()
	v.SetLive([]string{"reply one", "reply two"})
	first := out.String()
	if !strings.Contains(first, "one") || !strings.Contains(first, "reply one") || !strings.Contains(first, "reply two") {
		t.Fatalf("viewport lost transcript/live tail: %q", first)
	}
	out.Reset()
	v.SetReading(true)
	v.Scroll(1)
	if status := v.BrowseStatus(); !strings.Contains(status, "Browsing history") || !strings.Contains(status, "PgDn") {
		t.Fatalf("scroll status = %q", status)
	}
	if strings.Contains(out.String(), "↑ 浏览历史") {
		t.Fatalf("scroll hint should not consume a transcript row: %q", out.String())
	}
	out.Reset()
	v.Scroll(0)
	if status := v.BrowseStatus(); status != "" {
		t.Fatalf("tail status did not clear: %q", status)
	}
}

func TestAuthorizationPromptIsReplacedByOneTranscriptAuditLine(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 12 })
	_, _ = v.Write([]byte("assistant reply"))
	v.SetApprovalNotice("! Permission requested\n! edit · /tmp/output.txt", "? Allow once? [y/N]")
	if got := v.Transcript(80); !strings.Contains(got, "Permission requested") || !strings.Contains(got, "Allow once?") {
		t.Fatalf("temporary authorization prompt missing: %q", got)
	}
	if got := v.Transcript(80); !strings.Contains(got, "assistant reply\n\n! Permission requested") {
		t.Fatalf("authorization prompt is not separated from transcript: %q", got)
	}
	v.SetApprovalNotice("", "")
	_, _ = v.Write([]byte("✓ Approved once · edit · /tmp/output.txt\n"))
	got := v.Transcript(80)
	if strings.Contains(got, "Permission requested") || strings.Contains(got, "Allow once?") || !strings.Contains(got, "✓ Approved once · edit · /tmp/output.txt") {
		t.Fatalf("approval prompt was not replaced by a compact audit line: %q", got)
	}
}

func TestToolProgressUpdatesOneRowAndStopsAnimating(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 32, 1, 12 })
	v.AnimateTools = true
	v.StartToolCard("one", "grep", "grep 工具状态 with a long search target", "", 10, false)
	first := v.ScreenRows()[0]
	v.RefreshToolCards()
	second := v.ScreenRows()[0]
	if first == second || ansi.Strip(first) != ansi.Strip(second) || !strings.Contains(ansi.Strip(second), "0/1") {
		t.Fatalf("expected color motion on the same status text with a visible counter: %q → %q", first, second)
	}
	v.UpdateToolCard("one", "first result", time.Second, false, true)
	out.Reset()
	v.RefreshToolCards()
	if out.Len() != 0 {
		t.Fatal("idle interval between tool batches still repaints")
	}
	v.StartToolCard("two", "read", "read chat_window.go", "", 10, false)
	if got := ansi.Strip(v.ScreenRows()[0]); !strings.Contains(got, "1/2") || !strings.Contains(got, "read chat_window.go") {
		t.Fatalf("next call did not update the existing row: %q", got)
	}
	v.EndToolTurn()
	got := ansi.Strip(v.Transcript(80))
	if strings.Count(got, "▸") != 1 || !strings.Contains(got, "searched once") || !strings.Contains(got, "read 1 file") || !strings.Contains(got, "1 stopped") {
		t.Fatalf("expected one final summary with both batches and the unfinished call: %q", got)
	}
	out.Reset()
	v.RefreshToolCards()
	if out.Len() != 0 {
		t.Fatal("final summary still animates")
	}
	v.StartToolCard("three", "read", "read next.go", "", 10, false)
	if got := ansi.Strip(v.Transcript(80)); strings.Count(got, "▸") != 2 || !strings.Contains(got, "read next.go") {
		t.Fatalf("the next user turn should get its own summary: %q", got)
	}
}

func TestCollapsedToolGroupShowsEditDiffOnly(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 24 })
	v.AnimateTools = true
	v.StartToolCard("read", "read", "read config.json", "", 10, false)
	v.UpdateToolCard("read", "hidden read result", time.Second, false, true)
	v.StartToolCard("edit", "edit", "edit config.json", "", 10, false)
	v.UpdateToolCard("edit", " 5 context\n-6 old value\n+6 new value", time.Second, false, true)
	for _, finished := range []bool{false, true} {
		if finished {
			v.EndToolTurn()
		}
		styled := v.Transcript(80)
		pal := theme.Current()
		if !strings.Contains(styled, "\x1b["+pal.DiffAdded+"m+6 new value") || !strings.Contains(styled, "\x1b["+pal.DiffRemoved+"m-6 old value") {
			t.Fatalf("missing diff colors: %q", styled)
		}
		got := ansi.Strip(styled)
		for _, want := range []string{"▸", "edit config.json (+1/-1)", "-6 old value", "+6 new value"} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in collapsed group: %q", want, got)
			}
		}
		if strings.Contains(got, "hidden read result") {
			t.Fatalf("read output was expanded: %q", got)
		}
	}
	v.SetToolsExpanded(true)
	if got := ansi.Strip(v.Transcript(80)); strings.Count(got, "+6 new value") != 1 || !strings.Contains(got, "hidden read result") {
		t.Fatalf("expanded group duplicated the diff or hid the read result: %q", got)
	}
}

func TestIndependentDiffEntries(t *testing.T) {
	v := NewChatWindow(&bytes.Buffer{}, func() (int, int, int) { return 80, 1, 40 })
	finish := func(id, name string) {
		v.StartToolCard(id, name, name+" "+id, "", 10, false)
		v.UpdateToolCard(id, "+1 "+id, 0, false, true)
	}
	finish("a", "edit")
	v.Write([]byte("between\n"))
	finish("b", "write")
	if got := v.Transcript(80); !strings.Contains(got, "▸ edit a (+1/-0)\nbetween\n▾ write b (+1/-0)") || strings.Contains(got, "+1 a") || !strings.Contains(got, "+1 b") {
		t.Fatalf("unexpected automatic folds: %s", got)
	}
	if !v.ToggleToolGroupAtScreenRow(1) || v.ToggleToolGroupAtScreenRow(2) {
		t.Fatal("only the diff header should toggle")
	}
	finish("c", "edit")
	v.EndToolTurn()
	finish("d", "write")
	v.ToggleToolsExpanded()
	if !v.ToggleToolGroupAtScreenRow(0) {
		t.Fatal("missing group header")
	}
	for range 2 {
		got := ansi.Strip(v.Transcript(80))
		if strings.Contains(got, "+1 b") || strings.Count(got, "+1 a") != 1 || strings.Count(got, "+1 c") != 1 || strings.Count(got, "+1 d") != 1 {
			t.Fatalf("folds changed or duplicated: %s", got)
		}
		v.ToggleToolsExpanded()
	}
}

func TestToggleToolAtDocumentRow(t *testing.T) {
	v := NewChatWindow(&bytes.Buffer{}, func() (int, int, int) { return 80, 1, 3 })
	v.Write([]byte(strings.Repeat("x", 30) + "\n"))
	v.StartToolCard("a", "edit", "edit file", "", 10, false)
	v.UpdateToolCard("a", "+1 line", 0, false, true)
	v.SetReading(true)
	if v.ToggleToolAtDocumentRow(4, 20) || !v.ToggleToolAtDocumentRow(3, 20) || !v.ToggleToolAtDocumentRow(2, 20) || strings.Contains(v.Transcript(20), "+1 line") {
		t.Fatalf("wrong absolute header: %s", v.Transcript(20))
	}
}

func TestToolUpdateKeepsTextAfterFoldAnchored(t *testing.T) {
	v := NewChatWindow(&bytes.Buffer{}, func() (int, int, int) { return 40, 1, 3 })
	v.StartToolCard("a", "edit", "edit file", "", 10, false)
	v.UpdateToolCard("a", "+1 line", 0, false, true)
	v.Write([]byte("anchor\na\nb\nc\n"))
	v.SetTranscriptTop(4, 40)
	v.StartToolCard("b", "write", "write file", "", 10, false)
	v.UpdateToolCard("b", "+1 next", 0, false, true)
	if v.ScreenRows()[0] != "anchor" {
		t.Fatalf("lost text after fold: %v", v.ScreenRows())
	}
}

func TestScrolledDiffClickKeepsPaintedHeader(t *testing.T) {
	v := NewChatWindow(&bytes.Buffer{}, func() (int, int, int) { return 40, 4, 8 })
	v.Write([]byte("before\nmore\n"))
	v.StartToolCard("a", "edit", "edit file", "", 10, false)
	v.UpdateToolCard("a", strings.Repeat("+1 line\n", 20)+"+21 end", 0, false, true)
	v.Write([]byte("after\nmore\ntail\n"))
	v.SetLive([]string{"live", "reply"})
	v.SetTranscriptTop(2, 40)
	if row := v.DocumentRowAtViewportPosition(1, 40); row != 3 {
		t.Fatalf("visible header maps to row %d, want 3", row)
	}
	v.QueueScrollLines(1)
	if !v.ToggleToolGroupAtScreenRow(4) || strings.Contains(v.Transcript(40), "+1 line") {
		t.Fatal("missed visible diff header")
	}
	v.FlushPendingScroll()
	if v.ScrolledTop() != 2 || !v.ToggleToolGroupAtScreenRow(4) || v.ScrolledTop() != 2 || !strings.Contains(v.Transcript(40), "+21 end") {
		t.Fatalf("lost anchor or diff tail: %v", v.ScreenRows())
	}
	v.StartToolCard("b", "write", "write file", "", 10, false)
	v.UpdateToolCard("b", "+1 next", 0, false, true)
	if v.ScrolledTop() != 2 {
		t.Fatalf("new diff moved viewport: %v", v.ScreenRows())
	}
}

func TestToolCardsCollapseAndExpandTogether(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 30 })
	v.StartToolCard("read-1", "read", "read src/main.go", `{"path":"src/main.go"}`, 10, false)
	lines := make([]string, 12)
	for i := range lines {
		lines[i] = fmt.Sprintf("source line %02d", i+1)
	}
	v.UpdateToolCard("read-1", strings.Join(lines, "\n"), 1500*time.Millisecond, false, true)
	v.StartToolCard("grep-2", "grep", `grep "TODO"`, "{\n  \"pattern\": \"TODO\"\n}", 10, false)
	v.UpdateToolCard("grep-2", "match one\nmatch two", 250*time.Millisecond, false, true)

	collapsed := v.Transcript(80)
	if !strings.Contains(collapsed, "read 1 file") || !strings.Contains(collapsed, "searched once") || strings.Contains(collapsed, "source line") {
		t.Fatalf("only the summary should be visible by default: %q", collapsed)
	}
	if strings.Contains(collapsed, "╭") || strings.Contains(collapsed, "╰") || strings.Contains(collapsed, "┌") || strings.Contains(collapsed, "└") {
		t.Fatalf("single-line tool summaries should not have a frame: %q", collapsed)
	}
	v.ToggleToolsExpanded()
	expanded := v.Transcript(80)
	if !strings.Contains(expanded, "source line 12") || !strings.Contains(expanded, `"pattern": "TODO"`) || !strings.Contains(expanded, "Ctrl+O to collapse") || !strings.Contains(expanded, "╭") || !strings.Contains(expanded, "╰") || strings.Contains(expanded, "┌") || strings.Contains(expanded, "└") {
		t.Fatalf("global expansion should reveal all card details: %q", expanded)
	}
	v.ToggleToolsExpanded()
	if strings.Contains(v.Transcript(80), "source line 11") {
		t.Fatal("global collapse should apply to existing cards")
	}
}

func TestFailedToolCardAlwaysShowsFullOutputAndArguments(t *testing.T) {
	card := &ToolCard{
		Title:        "shell check config",
		Arguments:    `{"command":"check config"}`,
		Output:       "first line\nsecond line\nthird line\nfourth line",
		PreviewLines: 2,
		Duration:     1500 * time.Millisecond,
		Done:         true,
		Failed:       true,
	}
	failed := ansi.Strip(strings.Join(renderToolCard(card, false, 80), "\n"))
	for _, part := range []string{"first line", "second line", "third line", "fourth line", `{"command":"check config"}`, "Failed · 1.5s"} {
		if !strings.Contains(failed, part) {
			t.Errorf("collapsed failed card is missing %q: %q", part, failed)
		}
	}
	if strings.Contains(failed, "more lines") || strings.Contains(failed, "Ctrl+O to collapse") {
		t.Fatalf("failed card should not suggest hidden output: %q", failed)
	}

	card.Failed = false
	succeeded := ansi.Strip(strings.Join(renderToolCard(card, false, 80), "\n"))
	if strings.Contains(succeeded, "third line") || strings.Contains(succeeded, "fourth line") || strings.Contains(succeeded, `{"command":"check config"}`) || !strings.Contains(succeeded, "Ctrl+O") {
		t.Fatalf("successful card should remain compact while collapsed: %q", succeeded)
	}
}

func TestMultilineSuccessfulCommandStaysCompactUntilExpanded(t *testing.T) {
	card := &ToolCard{
		Title:        "$ python3 -c \"\nimport subprocess, shlex\nprint('done')\n\"",
		Arguments:    `{"command":"python3 -c ..."}`,
		Output:       "ok",
		PreviewLines: 2,
		Duration:     2 * time.Second,
		Done:         true,
	}
	collapsed := ansi.Strip(strings.Join(renderToolCard(card, false, 80), "\n"))
	if strings.Contains(collapsed, "import subprocess") || strings.Contains(collapsed, "print('done')") || strings.Contains(collapsed, "╭") || !strings.Contains(collapsed, "+3 command lines") || !strings.Contains(collapsed, "Ctrl+O") {
		t.Fatalf("successful multiline command should have one compact summary row: %q", collapsed)
	}

	expanded := ansi.Strip(strings.Join(renderToolCard(card, true, 80), "\n"))
	if !strings.Contains(expanded, "import subprocess") || !strings.Contains(expanded, "print('done')") || strings.Count(expanded, "╭─") != 1 || strings.Count(expanded, "╰─") != 1 {
		t.Fatalf("expanded command should show details with only one rounded start/end: %q", expanded)
	}
}

func TestToolCallsFoldIntoPerTurnSummaryAndToggleOnClick(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 12 })
	v.StartToolCard("cmd-1", "shell", "$ git status", `{"command":"git status"}`, 10, false)
	v.UpdateToolCard("cmd-1", "working tree clean", 25*time.Millisecond, false, true)
	v.StartToolCard("read-1", "read", "read README.md", `{"path":"README.md"}`, 10, false)
	v.UpdateToolCard("read-1", "# Hoshi", 12*time.Millisecond, false, true)
	v.EndToolTurn()

	collapsed := v.Transcript(80)
	if !strings.Contains(collapsed, "ran 1 command") || !strings.Contains(collapsed, "read 1 file") || !strings.Contains(collapsed, "▸") || strings.Contains(collapsed, "working tree clean") || strings.Contains(collapsed, "# Hoshi") {
		t.Fatalf("previous tool batch should become one summary: %q", collapsed)
	}
	row := -1
	for i, line := range v.ScreenRows() {
		if strings.Contains(line, "ran 1 command") {
			row = i
			break
		}
	}
	if row < 0 || !v.ToggleToolGroupAtScreenRow(row) {
		t.Fatalf("clicking the summary row did not expand the tool group (row=%d)", row)
	}
	expanded := v.Transcript(80)
	if !strings.Contains(expanded, "working tree clean") || !strings.Contains(expanded, "# Hoshi") || !strings.Contains(expanded, "▾") {
		t.Fatalf("expanded group should reveal all tool results: %q", expanded)
	}
	row = -1
	for i, line := range v.ScreenRows() {
		if strings.Contains(line, "ran 1 command") {
			row = i
			break
		}
	}
	if row < 0 || !v.ToggleToolGroupAtScreenRow(row) {
		t.Fatal("clicking the expanded summary did not collapse the tool group")
	}
	if strings.Contains(v.Transcript(80), "working tree clean") {
		t.Fatal("second click did not fold the tool group")
	}
}

func TestQueuedWheelScrollCanBeCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 6 })
		_, _ = v.Write([]byte("one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"))
		v.QueueScrollLines(3)
		v.CancelPendingScroll()
		time.Sleep(36 * time.Millisecond)
		synctest.Wait()
		v.mu.Lock()
		offset := v.offset
		v.mu.Unlock()
		if offset != 0 {
			t.Fatalf("cancelled scroll moved viewport to %d", offset)
		}
		v.QueueScrollLines(1)
		v.QueueScrollLines(1)
		time.Sleep(36 * time.Millisecond)
		synctest.Wait()
		v.mu.Lock()
		offset = v.offset
		v.mu.Unlock()
		if offset != 2 {
			t.Fatalf("queued wheel steps were not coalesced: offset=%d", offset)
		}
	})
}

func TestTranscriptRestoreFlushesWheelBeforeChangingViewport(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 6 })
	_, _ = v.Write([]byte("one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"))
	v.QueueScrollLines(3)
	// Mimic the generation-end restore: it must consume any queued wheel input
	// before calculating and installing the transcript position.
	v.SetTranscriptTop(0, 80)
	time.Sleep(60 * time.Millisecond)
	v.mu.Lock()
	offset := v.offset
	v.mu.Unlock()
	if offset != 4 {
		t.Fatalf("late wheel timer changed restored viewport: offset=%d, want 4", offset)
	}
}

func TestRestoreRegionPreservesViewportAndOnlyWritesAffectedRows(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 2, 6 })
	_, _ = v.Write([]byte("abcdefghij\nsecond row\nthird row\nfourth row\nfifth row\nsixth row\n"))
	v.ScrollLines(1)
	offset := v.offset
	v.SetReading(true)
	out.Reset()
	v.RestoreRegion(2, 3, 4, 1)
	got := out.String()
	if !strings.Contains(got, "\x1b[2;1H") || !strings.Contains(got, "abcdefghij") {
		t.Fatalf("covered cells not restored: %q", got)
	}
	if strings.Contains(got, "\x1b[2J") || strings.Contains(got, "\x1b[2K") || strings.Contains(got, "second row") || v.offset != offset {
		t.Fatalf("restoring overlay damaged viewport: %q offset=%d", got, v.offset)
	}
}

func TestDragSelectionKeepsLiveViewportStableUntilRelease(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 3 })
	v.SetLive([]string{"live first", "live second", "live third"})
	before := v.ScreenRows()
	v.SelectScreenRange(true, 0, 0, 0, 3)
	v.SetLive([]string{"replacement", "new second", "new third", "new fourth"})
	if got := v.ScreenRows(); !strings.Contains(got[0], "live") {
		t.Fatalf("stream moved selection: %q", got)
	}
	if before[0] != "live first" {
		t.Fatalf("live snapshot=%q", before)
	}
	v.SelectScreenRange(false, 0, 0, 0, 0)
	if got := v.ScreenRows(); got[0] != "new second" {
		t.Fatalf("release did not refresh: %q", got)
	}
}

func TestFocusedTranscriptCollapsesToolsWithoutMutation(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 20 })
	_, _ = v.Write([]byte("question\n"))
	x := v.PutActivity(nil, Activity{Title: "read private file", Open: true, Body: "tool output", Calls: []ActivityCall{{Name: "read"}, {Name: "read"}}})
	v.PutActivity(nil, Activity{Title: "run command", Body: "result", Calls: []ActivityCall{{Name: "shell", Failed: true}}})
	_, _ = v.Write([]byte("answer\n"))
	original := v.Transcript(80)
	focused := v.FocusedTranscript(80)
	if !strings.Contains(focused, "question") || !strings.Contains(focused, "answer") || strings.Contains(focused, "private file") || strings.Contains(focused, "tool output") || strings.Contains(focused, "result") || strings.Count(focused, "Tool activity") != 1 || !strings.Contains(focused, "read ×2") || !strings.Contains(focused, "shell ×1") || !strings.Contains(focused, "failed 1") || !strings.Contains(focused, "✓✗ Tool activity") || !strings.Contains(focused, "\n\n  ✓✗ Tool activity") {
		t.Fatalf("focused transcript: %q", focused)
	}
	if !x.Open || v.Transcript(80) != original {
		t.Fatal("focus mode mutated original activity")
	}
}

func TestFocusedToolsSharedBetweenChatAndReader(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 20 })
	v.PutActivity(nil, Activity{Title: "private tool details", Calls: []ActivityCall{{Name: "read"}}})
	if !v.ToggleFocusedTools() {
		t.Fatal("focus not enabled")
	}
	if text := v.Transcript(80); strings.Contains(text, "private tool details") || !strings.Contains(text, "read") {
		t.Fatalf("reader: %q", text)
	}
	out.Reset()
	v.SetReading(true)
	v.SetReading(false)
	if strings.Contains(out.String(), "private tool details") || !strings.Contains(out.String(), "read") {
		t.Fatalf("chat: %q", out.String())
	}
	if v.ToggleFocusedTools() {
		t.Fatal("focus not disabled")
	}
	if !strings.Contains(v.Transcript(80), "private tool details") {
		t.Fatal("original tool detail was not restored")
	}
}

func TestFocusedToolSummariesUseCheckAndCrossWithBlankSeparation(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 100, 1, 20 })
	_, _ = v.Write([]byte("question\n"))
	v.PutActivity(nil, Activity{Title: "read ok", Calls: []ActivityCall{{Name: "read"}, {Name: "grep"}}})
	_, _ = v.Write([]byte("middle\n"))
	v.PutActivity(nil, Activity{Title: "bash failed", Body: "secret failure detail", Calls: []ActivityCall{{Name: "bash", Failed: true}}})
	_, _ = v.Write([]byte("answer\n"))
	got := ansi.Strip(v.FocusedTranscript(100))
	if !strings.Contains(got, "\n\n  ✓ Tool activity · 2 · read ×1 · grep ×1") {
		t.Fatalf("success summary: %q", got)
	}
	if !strings.Contains(got, "\n\n  ✗ Tool activity · 1 · bash ×1 · failed 1") {
		t.Fatalf("failure summary: %q", got)
	}
	if strings.Contains(got, "secret failure detail") || strings.Contains(got, "bash failed") {
		t.Fatalf("failure detail not folded: %q", got)
	}
}

func TestFocusedToolSummaryDoesNotDoubleCountDiffAndWraps(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 80, 1, 20 })
	v.StartToolCard("1", "edit", "edit file", "{}", 3, false)
	v.UpdateToolCard("1", "+line", time.Second, false, true)
	v.StartToolCard("2", "shell", "run", "{}", 3, false)
	got := v.FocusedTranscript(80)
	if !strings.Contains(got, "Tool activity · 2 · edit ×1 · shell ×1 · running 1") {
		t.Fatalf("summary: %q", got)
	}
	for _, row := range strings.Split(v.FocusedTranscript(16), "\n") {
		if ansi.StringWidth(row) >= 16 {
			t.Fatalf("row too wide: %q", row)
		}
	}
}

func TestChatWindowSplitEscapesAndResize(t *testing.T) {
	var out bytes.Buffer
	width := 40
	v := NewChatWindow(&out, func() (int, int, int) { return width, 2, 8 })
	for _, chunk := range []string{"\x1b[31", "mhello\x1b]0;private-title", "\a world\n"} {
		_, _ = v.Write([]byte(chunk))
	}
	if strings.Contains(out.String(), "private-title") || !strings.Contains(out.String(), "hello") {
		t.Fatalf("escape parsing: %q", out.String())
	}
	out.Reset()
	width = 8
	v.Paint(false)
	if !strings.Contains(out.String(), "hello w") || !strings.Contains(out.String(), "orld") {
		t.Fatalf("resize lost wrapped content: %q", out.String())
	}
}

func TestChatWindowBrowsePositionTracksVisibleTop(t *testing.T) {
	var out bytes.Buffer
	width, height, top := 40, 6, 2
	v := NewChatWindow(&out, func() (int, int, int) { return width, top, height })
	_, _ = v.Write([]byte("one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\n"))
	first, total := v.BrowsePosition(width)
	if first != total-(height-top+1) {
		t.Fatalf("tail position=(%d,%d)", first, total)
	}
	v.Scroll(1)
	scrolled, _ := v.BrowsePosition(width)
	if scrolled != max(0, first-(height-top)) {
		t.Fatalf("scrolled position=%d, want %d", scrolled, max(0, first-(height-top)))
	}
}

func TestChatWindowCanRestoreTranscriptTop(t *testing.T) {
	var out bytes.Buffer
	width, height, top := 64, 22, 2
	v := NewChatWindow(&out, func() (int, int, int) { return width, top, height })
	for i := 0; i < 90; i++ {
		_, _ = fmt.Fprintf(v, "HISTORY-LINE-%03d\n", i)
	}
	want := 31
	v.SetTranscriptTop(want, width)
	got, _ := v.BrowsePosition(width)
	if got != want {
		t.Fatalf("restored top=%d, want %d", got, want)
	}
	v.SetReading(true)
	v.SetTranscriptTop(44, width)
	v.SetReading(false)
	got, _ = v.BrowsePosition(width)
	if got != 44 {
		t.Fatalf("reader top was not synchronized on return: got %d, want 44", got)
	}
}

func TestStreamingKeepsScrolledViewportAndFollowsTail(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 1, 4 })
	_, _ = v.Write([]byte("one\ntwo\nthree\nfour\nfive\nsix\n"))
	v.SetLive([]string{"live one", "live two"})
	v.ScrollLines(3)
	want := v.ScrolledTop()
	v.SetLive([]string{"live one", "live two", "live three", "live four"})
	if got := v.ScrolledTop(); got != want {
		t.Fatalf("growing stream moved viewport: got %d want %d", got, want)
	}
	v.SetLive([]string{"live one"})
	if got := v.ScrolledTop(); got != want {
		t.Fatalf("shrinking stream moved viewport: got %d want %d", got, want)
	}
	v.Scroll(0)
	v.SetLive([]string{"live one", "live two"})
	if got := v.ScrolledTop(); got != -1 {
		t.Fatalf("tail follow stopped: top=%d", got)
	}
}

func TestChatWindowIgnoresCursorControlInOutput(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 2, 8 })
	_, _ = v.Write([]byte("first\r\x1b[2Ksecond\n"))
	if strings.Contains(out.String(), "\r\x1b[2Ksecond") || !strings.Contains(out.String(), "second") || strings.Contains(out.String(), "first") {
		t.Fatalf("output control leaked or line replacement failed: %q", out.String())
	}
}

func TestScreenCellSliceClipsWideGlyphsWithoutChangingColumns(t *testing.T) {
	for _, tt := range []struct {
		row        string
		start, end int
		want       string
	}{
		{"ab界cd", 3, 6, " cd"},
		{"ab界cd", 0, 3, "ab "},
		{"中文日本語", 1, 7, " 文日 "},
		{"x👩‍💻y", 2, 5, " y "},
		{"short", 8, 11, "   "},
	} {
		got := screenCellSlice(tt.row, tt.start, tt.end, "")
		if plain := ansi.Strip(got); plain != tt.want || ansi.StringWidth(got) != tt.end-tt.start {
			t.Errorf("slice(%q,%d,%d)=%q width=%d; want %q", tt.row, tt.start, tt.end, plain, ansi.StringWidth(got), tt.want)
		}
	}
}

func TestOverlayComposesWideEdgesAndRestoresFullGlyphs(t *testing.T) {
	theme.Set("blue")
	t.Cleanup(func() { theme.Set("default") })
	var out bytes.Buffer
	v := NewChatWindow((&FullScreen{}).BackgroundWriter(&out), func() (int, int, int) { return 20, 2, 3 })
	v.SetLive([]string{"中文日本語中文日本", "second row"})
	original := append([]string(nil), v.previous...)
	out.Reset()
	v.PaintOverlay(2, 2, []string{"[menu]"})
	got := out.String()
	if !strings.Contains(ansi.Strip(got), " [menu] 語中文日本") {
		t.Fatalf("overlay moved columns or split glyphs: %q", got)
	}
	if strings.Join(original, "\n") != strings.Join(v.previous, "\n") {
		t.Fatal("overlay modified original viewport")
	}
	out.Reset()
	v.RestoreRegion(2, 2, 6, 1)
	if !strings.Contains(out.String(), "中文日本語中文日本") || strings.Contains(out.String(), "\x1b[2K") {
		t.Fatalf("restore lost full glyphs: %q", out.String())
	}
}

func TestChatWindowWriteBlockReflowsOnResize(t *testing.T) {
	width := 40
	v := NewChatWindow(io.Discard, func() (int, int, int) { return width, 1, 20 })
	calls := 0
	text := "第一段用于测试窗口宽度变化时是否会自适应重排，而不是产生锯齿状的二次折行。"
	v.WriteBlock(func(w int) []string {
		calls++
		parts := strings.Split(AvoidLineStartPunctuation(text, max(1, w-3)), "\n")
		for i := range parts {
			if i == 0 {
				parts[i] = "✦ " + parts[i]
			} else {
				parts[i] = ChatIndent + parts[i]
			}
		}
		return parts
	})
	v.EnsureBlankLine()
	_, _ = v.Write([]byte("next\n"))

	wide := strings.Split(v.Transcript(80), "\n")
	if len(wide) != 3 || wide[1] != "" || wide[2] != "next" {
		t.Fatalf("wide transcript = %#v, want 1 reply row + blank + next", wide)
	}
	beforeCache := calls
	_ = v.Transcript(80)
	if calls != beforeCache {
		t.Fatalf("expected cached block for same width, got %d calls (was %d)", calls, beforeCache)
	}

	narrow := strings.Split(v.Transcript(24), "\n")
	if len(narrow) <= len(wide) {
		t.Fatalf("narrow transcript did not reflow to more rows: %#v", narrow)
	}
	for i, row := range narrow[:len(narrow)-2] {
		if ansi.StringWidth(row) >= 24 {
			t.Fatalf("narrow row %d too wide (%d): %q", i, ansi.StringWidth(row), row)
		}
		if i == 0 && !strings.HasPrefix(row, "✦ ") {
			t.Fatalf("first row missing assistant marker: %q", row)
		}
		if i > 0 && !strings.HasPrefix(row, ChatIndent) {
			t.Fatalf("continuation row %d missing indent: %q", i, row)
		}
	}

	rewidened := strings.Split(v.Transcript(80), "\n")
	if len(rewidened) != 3 {
		t.Fatalf("rewidened transcript stayed narrow: %#v", rewidened)
	}
}

func TestWrapTranscriptTextIndentsAssistantMarker(t *testing.T) {
	rows := wrapTranscriptText("\x1b[35m✦\x1b[0m 一二三四五六七八", 12)
	if len(rows) < 2 {
		t.Fatalf("expected wrapped rows, got %#v", rows)
	}
	if !strings.HasPrefix(ansi.Strip(rows[0]), "✦ ") {
		t.Fatalf("first row = %q", rows[0])
	}
	for i, row := range rows[1:] {
		if !strings.HasPrefix(ansi.Strip(row), ChatIndent) {
			t.Fatalf("continuation row %d missing ChatIndent: %q", i+1, row)
		}
	}
}

func TestChatWindowScrollbarVisibilityChangesContentWidth(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 2, 6 })
	v.SetScrollbarVisible(true)
	width, _, bar := v.chromeLocked(40, 5)
	if width != 39 || !bar {
		t.Fatalf("shown width=%d bar=%v", width, bar)
	}
	v.SetScrollbarVisible(false)
	width, _, bar = v.chromeLocked(40, 5)
	if width != 40 || bar {
		t.Fatalf("hidden width=%d bar=%v", width, bar)
	}
}

func TestChatWindowGutterUsesWrappedDocumentRows(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 1, 5 })
	v.RelativeLineNumbers = func() bool { return true }
	v.WriteBlock(func(width int) []string {
		if width >= 37 {
			return strings.Split(strings.TrimSuffix(strings.Repeat("x\n", 100), "\n"), "\n")
		}
		return strings.Split(strings.TrimSuffix(strings.Repeat("x\n", 101), "\n"), "\n")
	})
	width, gutter, _ := v.chromeLocked(40, 5)
	if width != 36 || gutter != 4 {
		t.Fatalf("width=%d gutter=%d", width, gutter)
	}
}

func TestChatWindowGutterIgnoresTrailingSeparator(t *testing.T) {
	v := NewChatWindow(io.Discard, func() (int, int, int) { return 40, 1, 5 })
	v.RelativeLineNumbers = func() bool { return true }
	_, _ = v.Write([]byte(strings.Repeat("x\n", 99)))
	v.EnsureBlankLine()
	width, gutter, _ := v.chromeLocked(40, 5)
	readerWidth, readerGutter := relativeContentWidth(40, func(w int) int { return len(transcriptRows(v.Transcript(w), w)) })
	if width != readerWidth || gutter != readerGutter || gutter != 3 {
		t.Fatalf("chat=(%d,%d) reader=(%d,%d)", width, gutter, readerWidth, readerGutter)
	}
}

func TestChatEntryCachesGutterProbeWidths(t *testing.T) {
	calls := 0
	e := chatEntry{render: func(width int) []string { calls++; return []string{fmt.Sprint(width)} }}
	for i := 0; i < 5; i++ {
		e.wrapped(37)
		e.wrapped(36)
	}
	if calls != 2 {
		t.Fatalf("rendered %d times, want once per width", calls)
	}
}

func TestChatWindowRelativeNumbersUseOneBasedCurrentLineAndTildeFillers(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 2, 6 })
	v.RelativeLineNumbers = func() bool { return true }
	v.ScreenHeight = func() int { return 20 }
	_, _ = v.Write([]byte("new session"))
	v.Paint(true)
	rows := v.ScreenRows()
	if len(rows) == 0 || !strings.HasPrefix(ansi.Strip(rows[0]), " 1 new session") {
		t.Fatalf("initial line should start at 1: %#v", rows)
	}
	if !strings.Contains(ansi.Strip(rows[1]), " ~ ") {
		t.Fatalf("blank line marker should stay in gutter: %#v", rows)
	}
}

func TestChatColoredScrollFrameRestoresBackgroundAfterGutter(t *testing.T) {
	theme.SetTheme(theme.Blue())
	t.Cleanup(func() { theme.Set("default") })
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 2, 6 })
	v.Color = true
	v.ShowScrollbar = true
	v.RelativeLineNumbers = func() bool { return true }
	for i := 1; i <= 12; i++ {
		_, _ = v.Write([]byte(fmt.Sprintf("line %02d\n", i)))
	}
	v.SaveTranscriptCursor(36, 9, 0)
	out.Reset()
	v.SetTranscriptTop(7, 40)
	frame := out.String()
	gutter := renderRelativeLineNumber(7, 9, 3, true)
	fg, bg := documentColors(theme.Current(), true)
	want := string(restoreDocumentColors(nil, []byte(gutter), fg, bg)) + "line 08"
	if !strings.Contains(frame, want) || !strings.Contains(frame, "\x1b[?2026h") || strings.Contains(frame, "\x1b[2J") {
		t.Fatalf("colored scroll frame lost its background or cleared the screen: %q", frame)
	}
	out.Reset()
	v.Paint(false)
	if out.Len() != 0 {
		t.Fatalf("unchanged frame was repainted: %q", out.String())
	}
}

func TestChatWindowKeepsRelativeLineNumbersAndScrollbarInInsertMode(t *testing.T) {
	var out bytes.Buffer
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 2, 6 })
	v.ShowScrollbar = true
	v.RelativeLineNumbers = func() bool { return true }
	v.ScreenHeight = func() int { return 20 }
	for i := 1; i <= 12; i++ {
		_, _ = v.Write([]byte(fmt.Sprintf("line %02d\n", i)))
	}
	// Content width is 40 - 3 (gutter for height 20) - 1 (scrollbar) = 36.
	v.SaveTranscriptCursor(36, 9, 0)
	v.SetTranscriptTop(7, 40)
	out.Reset()
	v.Paint(true)
	rows := v.ScreenRows()
	if len(rows) != 5 {
		t.Fatalf("rows=%d, want 5: %#v", len(rows), rows)
	}
	// Top visible row is index 7 ("line 08"), cursor is index 9 ("line 10").
	wantPrefixes := []string{" 2 line 08", " 1 line 09", "10 line 10", " 1 line 11", " 2 line 12"}
	hasThumb, hasTrack := false, false
	for i, want := range wantPrefixes {
		plain := ansi.Strip(rows[i])
		if !strings.HasPrefix(plain, want) {
			t.Fatalf("row %d = %q, want prefix %q", i, plain, want)
		}
		if ansi.StringWidth(plain) != 40 {
			t.Fatalf("row %d width = %d, want 40: %q", i, ansi.StringWidth(plain), plain)
		}
		if strings.HasSuffix(plain, "█") {
			hasThumb = true
		}
		if strings.HasSuffix(plain, "░") {
			hasTrack = true
		}
	}
	if !hasThumb || !hasTrack {
		t.Fatalf("expected scrollbar thumb and track in Insert mode, rows=%#v", rows)
	}
}
