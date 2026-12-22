package terminal

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestEditorToastLifecycleAndExpiry(t *testing.T) {
	ed := &Editor{}
	if _, ok := ed.ActiveToast(); ok {
		t.Fatal("unexpected active toast on fresh editor")
	}
	painted := 0
	ed.PaintBody = func() { painted++ }
	ed.ShowToast("Model: claude", ToastInfo, 50*time.Millisecond)
	toast, ok := ed.ActiveToast()
	if !ok || toast.Text != "Model: claude" || toast.Level != ToastInfo {
		t.Fatalf("active toast = %+v, ok=%v", toast, ok)
	}
	if painted != 1 {
		t.Fatalf("ShowToast painted %d times, want 1", painted)
	}
	time.Sleep(70 * time.Millisecond)
	if _, ok := ed.ActiveToast(); ok {
		t.Fatal("expired toast should auto-clear")
	}
	ed.ShowToast("dismiss me", ToastWarning, time.Minute)
	ed.ClearToast()
	if _, ok := ed.ActiveToast(); ok {
		t.Fatal("ClearToast did not clear toast")
	}
}

func TestCornerBadgesOverlayRightAlignedAndPreserveWideGlyphs(t *testing.T) {
	lines := []string{
		"  中文测试中文测试中文测试中文测试",
		"  second row of transcript",
	}
	badges := []CornerBadge{
		{Text: "↓ 12 · G", Persistent: true, Action: "follow"},
		{Text: "Theme: blue", Level: ToastInfo, Action: "dismiss"},
	}
	hits := applyCornerBadges(lines, badges, 39, false, "")
	if len(hits) != 2 {
		t.Fatalf("hits = %+v, want 2", hits)
	}
	if !strings.HasSuffix(ansi.Strip(lines[0]), " ↓ 12 · G ") || ansi.StringWidth(lines[0]) != 39 {
		t.Fatalf("row 0 = %q (width=%d)", lines[0], ansi.StringWidth(lines[0]))
	}
	if !strings.HasSuffix(ansi.Strip(lines[1]), " Theme: blue ") || ansi.StringWidth(lines[1]) != 39 {
		t.Fatalf("row 1 = %q (width=%d)", lines[1], ansi.StringWidth(lines[1]))
	}
	if hits[0].row != 0 || hits[0].action != "follow" || hits[1].row != 1 || hits[1].action != "dismiss" {
		t.Fatalf("unexpected hit metadata: %+v", hits)
	}
}

func TestChatWindowRendersTopRightToastBesideScrollbar(t *testing.T) {
	var out bytes.Buffer
	ed := &Editor{}
	ed.ShowToast("Model: gpt-5", ToastInfo, time.Minute)
	v := NewChatWindow(&out, func() (int, int, int) { return 40, 2, 5 })
	v.ShowScrollbar = true
	v.CornerBadges = ed.CornerBadges
	for i := 0; i < 8; i++ {
		_, _ = v.Write([]byte("  hello transcript\n"))
	}
	rows := v.ScreenRows()
	if len(rows) != 4 {
		t.Fatalf("rows=%d, want 4", len(rows))
	}
	first := ansi.Strip(rows[0])
	if !strings.Contains(first, " Model: gpt-5 ") {
		t.Fatalf("missing top-right toast in ChatWindow row 0: %q", first)
	}
	if !strings.HasSuffix(first, "█") && !strings.HasSuffix(first, "░") {
		t.Fatalf("toast overwrote scrollbar: %q", first)
	}
	if ansi.StringWidth(first) != 40 {
		t.Fatalf("row 0 width = %d, want 40: %q", ansi.StringWidth(first), first)
	}
}
