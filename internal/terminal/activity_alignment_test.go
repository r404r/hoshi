package terminal

import (
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestActivityAlignmentWrapAndClick(t *testing.T) {
	v := NewChatWindow(io.Discard, func() (int, int, int) { return 24, 1, 20 })
	v.PutActivity(nil, Activity{Title: "搜索中文路径和较长的搜索条件", Marker: " ", Body: "内容内容内容内容内容内容"})
	for _, width := range []int{12, 24, 80} {
		rows := strings.Split(v.Transcript(width), "\n")
		for i, row := range rows {
			prefix := ChatIndent + " "
			if i > 0 {
				prefix = ChatIndent
			}
			if !strings.HasPrefix(ansi.Strip(row), prefix) || ansi.StringWidth(row) > width {
				t.Fatalf("width %d: %q", width, row)
			}
		}
	}
	if !v.ToggleToolAtDocumentRow(0, 24) || !strings.Contains(v.Transcript(24), "内容") {
		t.Fatalf("click failed: %s", v.Transcript(24))
	}
	for i, row := range strings.Split(v.Transcript(24), "\n") {
		prefix := ChatIndent + " "
		if i > 0 {
			prefix = ChatIndent
		}
		if !strings.HasPrefix(ansi.Strip(row), prefix) {
			t.Fatal(row)
		}
	}
}
