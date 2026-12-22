package terminal

import (
	"github.com/charmbracelet/x/ansi"
	"io"
	"strings"
	"testing"
)

func TestCompactMiddle(t *testing.T) {
	if compactMiddle("$ pwd", 20) != "$ pwd" {
		t.Fatal("short command changed")
	}
	v := NewChatWindow(io.Discard, func() (int, int, int) { return 60, 1, 20 })
	title := "! $ cd /project && " + strings.Repeat("检查", 40) + " | head -5 · 9ms"
	v.PutActivity(nil, Activity{Title: title, Command: true, Body: "output"})
	for w := 24; w <= 80; w++ {
		s := v.Transcript(w)
		if strings.Contains(s, "\n") || ansi.StringWidth(s) >= w || !strings.HasPrefix(s, ChatIndent+" Warning:") || !strings.Contains(s, " … ") || !strings.HasSuffix(s, "9ms") {
			t.Fatalf("%d: %q", w, s)
		}
	}
	if !v.ToggleToolAtDocumentRow(0, 60) || !strings.Contains(strings.ReplaceAll(v.Transcript(60), "\n  ", ""), strings.TrimPrefix(title, "! ")) || !strings.Contains(v.Transcript(60), "output") {
		t.Fatal(v.Transcript(60))
	}
}
