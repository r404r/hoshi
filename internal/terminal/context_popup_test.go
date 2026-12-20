package terminal

import (
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestContextPopupInReaderAfterScrolling(t *testing.T) {
	ed, out := withKeys(t, "\x1b[<64;1;1M\x1b[<0;2;24M\x1b[<0;2;24m\x1b[<0;2;24M\x1b[<0;2;24mq")
	ed.InAltScreen = true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	ed.Transcript = func(int) string { return strings.Repeat("history\n", 50) }
	ed.anchor = bottomAnchor{active: true, width: 80, height: 24, lines: 1, composer: 1}
	ed.activeScreen = &screen{out: ed.out, fd: -1, anchor: &ed.anchor, composer: 1}
	ed.ContextDetails = func(int) (int, []string) { return 10, []string{"CONTEXT CARD"} }
	ed.PaintOverlay = func(int, int, []string) {}
	ed.RestoreRegion = func(int, int, int, int) {}
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "CONTEXT CARD") || ed.contextPopupHeight != 0 {
		t.Fatalf("reader popup failed: %q", out.String())
	}
}

func TestRightStatusPopupAndScroll(t *testing.T) {
	e, out := withKeys(t, "")
	e.InAltScreen = true
	e.anchor = bottomAnchor{active: true, width: 80, height: 8, lines: 1, composer: 1}
	e.activeScreen = &screen{out: e.out, anchor: &e.anchor}
	e.PaintOverlay = func(int, int, []string) {}
	e.RestoreRegion = func(int, int, int, int) {}
	e.ContextDetails = func(int) (int, []string) { return 15, []string{"LEFT"} }
	e.ModelDetails = func(int) (int, []string) { return 60, []string{"RIGHT", "---", "2", "3", "4", "5", "6", "LAST"} }
	if e.handleContextClick(7, 30) {
		t.Fatal("gap should not be clickable")
	}
	if !e.handleContextClick(7, 75) || e.contextPopupSide != 2 || e.contextPopupLeft != 33 || !strings.Contains(out.String(), "RIGHT") {
		t.Fatalf("right card not opened: %q", out.String())
	}
	if !e.scrollContextPopup(keyWheelDown, "40;2") || e.contextPopupScroll == 0 || !strings.Contains(out.String(), "LAST") {
		t.Fatalf("scroll did not reveal last row: %q", out.String())
	}
}

func TestContextPopupClickAndRestore(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	theme.Set("blue")
	t.Cleanup(func() { theme.Set("default") })
	e, out := withKeys(t, "")
	e.InAltScreen = true
	e.anchor = bottomAnchor{active: true, width: 80, height: 24, lines: 1, composer: 1}
	e.activeScreen = &screen{out: e.out, anchor: &e.anchor}
	e.ContextDetails = func(int) (int, []string) { return 10, []string{"Context details", "Used: 1k / 8k"} }
	var restored bool
	e.PaintOverlay = func(int, int, []string) {}
	e.RestoreRegion = func(top, left, width, height int) { restored = true }
	if e.handleContextClick(22, 0) || e.handleContextClick(23, 11) {
		t.Fatal("unexpected hit")
	}
	if !e.handleContextClick(23, 1) || e.contextPopupTop != 20 || !strings.Contains(out.String(), "Context details") {
		t.Fatalf("popup top=%d output=%q", e.contextPopupTop, out.String())
	}
	if !strings.Contains(out.String(), "38;2;255;255;255;48;2;0;0;135") {
		t.Fatalf("card does not use white border and chat background: %q", out.String())
	}
	if !e.handleContextClick(23, 1) || !restored || e.contextPopupHeight != 0 {
		t.Fatal("toggle did not restore")
	}
}
