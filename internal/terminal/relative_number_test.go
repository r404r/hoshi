package terminal

import (
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestRelativeContentWidthConvergesAfterWrapping(t *testing.T) {
	var widths []int
	content, gutter := relativeContentWidth(39, func(width int) int {
		widths = append(widths, width)
		if width == 36 {
			return 100
		}
		return 101
	})
	if content != 35 || gutter != 4 || len(widths) != 2 {
		t.Fatalf("content=%d gutter=%d passes=%v", content, gutter, widths)
	}
	if got := renderRelativeLineNumber(999999, 999999, relativeGutterWidth(1000000), false); got != "1000000 " {
		t.Fatalf("large current line truncated: %q", got)
	}
}

func TestReaderReusesGutterProbeRowsOnRedraw(t *testing.T) {
	ed, _ := withKeys(t, "jjjjq")
	ed.InAltScreen, ed.ModalEditing, ed.RelativeLineNumbers = true, true, true
	ed.BrowserPolicy = loadBrowserPolicy(t)
	calls := 0
	ed.Transcript = func(int) string { calls++; return strings.Repeat("line\n", 150) }
	if err := ed.browseTranscript(-1); err != nil {
		t.Fatal(err)
	}
	if calls > 3 {
		t.Fatalf("transcript wrapped %d times for unchanged redraws", calls)
	}
}

func TestRelativeGutterUsesThemeAndRightAlignedCell(t *testing.T) {
	plain := renderRelativeLineNumber(3, 1, 3, false)
	if plain != " 2 " {
		t.Fatalf("plain gutter=%q, want right-aligned relative 2", plain)
	}
	current := renderRelativeLineNumber(1, 1, 3, false)
	if current != " 2 " {
		t.Fatalf("current gutter=%q, want one-based current line 2", current)
	}
}

func TestCurrentRelativeNumberGutterUsesFocusBackground(t *testing.T) {
	gutter := renderRelativeLineNumber(4, 4, 3, true)
	highlighted := highlightTranscriptRow(gutter, 3)
	if !strings.Contains(highlighted, transcriptHighlightSeq()) {
		t.Fatalf("current gutter lacks row highlight: %q", highlighted)
	}
	if ansi.StringWidth(highlighted) != 3 {
		t.Fatalf("highlighted gutter width=%d", ansi.StringWidth(highlighted))
	}
}

func TestWordUnderCursorUsesUnicodeAndScreenColumns(t *testing.T) {
	row := "\x1b[31m中文\x1b[0m word_2 👩‍💻"
	for _, tc := range []struct {
		col  int
		want string
	}{{0, "中文"}, {2, "中文"}, {5, "word_2"}, {10, "word_2"}, {12, ""}} {
		if got := wordUnderCursor(row, tc.col); got != tc.want {
			t.Errorf("column %d: got %q want %q", tc.col, got, tc.want)
		}
	}
}

func TestWordSearchStartsAdjacentToCursor(t *testing.T) {
	v := transcriptView{rows: []string{"cat dog cat", "cat"}, row: 0, column: 1}
	if !v.searchWordAtCursor(false, 4) || v.row != 0 || v.column != 8 {
		t.Fatalf("forward word search at %d:%d", v.row, v.column)
	}
	v = transcriptView{rows: []string{"cat dog cat", "cat"}, row: 1, column: 1}
	if !v.searchWordAtCursor(true, 4) || v.row != 0 || v.column != 8 {
		t.Fatalf("backward word search at %d:%d", v.row, v.column)
	}
}

func TestCountedNormalMotionMovesMultipleRows(t *testing.T) {
	v := transcriptView{rows: []string{"0", "1", "2", "3", "4", "5"}, row: 0, policy: DefaultBrowserPolicy()}
	pending := ""
	if !v.vimScroll(keyText, "4", 4, &pending) {
		t.Fatal("count digit not handled")
	}
	if !v.move(keyText, "j", 4) || v.row != 4 {
		t.Fatalf("counted j row=%d, want 4", v.row)
	}
}

func TestRelativeLineNumberLabelUsesOneBasedCursorAndDistance(t *testing.T) {
	for _, tc := range []struct {
		row, cursor int
		want        string
	}{
		{4, 4, "5"}, {2, 4, "2"}, {9, 4, "5"}, {0, 0, "1"},
	} {
		if got := relativeLineNumberLabel(tc.row, tc.cursor); got != tc.want {
			t.Fatalf("relativeLineNumberLabel(%d,%d)=%q, want %q", tc.row, tc.cursor, got, tc.want)
		}
	}
}

func TestCountPrefixAccumulatesDigitsAndIgnoresZeroAtStart(t *testing.T) {
	count := 0
	for _, digit := range []rune{'0', '4', '2'} {
		count = appendCountDigit(count, digit)
	}
	if count != 42 {
		t.Fatalf("count=%d, want 42", count)
	}
	if got := appendCountDigit(0, '0'); got != 0 {
		t.Fatalf("leading zero became count %d", got)
	}
}

func TestCountedReaderInput(t *testing.T) {
	for keys, want := range map[string]int{"12k": 2, "gg10j2k": 8, "4G": 3, "12gg": 11, "5\x1bk": 13, "gg2j3k": 0, "gg*1000000N": 0} {
		t.Run(keys, func(t *testing.T) {
			ed, _ := withKeys(t, keys+"q")
			ed.InAltScreen, ed.ModalEditing, ed.RelativeLineNumbers = true, true, true
			ed.BrowserPolicy = loadBrowserPolicy(t)
			ed.Transcript = func(int) string { return "cat\n1\n2\n3\n4\ncat\n6\n7\n8\n9\ncat\n11\n12\n13\n14" }
			got := -1
			ed.SaveTranscriptCursor = func(_, row, _ int) { got = row }
			if err := ed.browseTranscript(-1); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("row=%d, want %d", got, want)
			}
		})
	}
}

func TestCountPrefixDefaultsToOne(t *testing.T) {
	if got := effectiveCount(0); got != 1 {
		t.Fatalf("effective count=%d, want 1", got)
	}
}
