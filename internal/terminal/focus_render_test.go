package terminal

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestComposerFocusHidesPlaceholderAndPreservesDraft(t *testing.T) {
	for _, name := range theme.Names() {
		pal, ok := theme.Lookup(name)
		if !ok {
			t.Fatalf("theme %q not found", name)
		}
		t.Run(pal.Name, func(t *testing.T) {
			if pal.ComposerBG != pal.Background {
				t.Fatalf("unfocused composer background %q differs from session background %q", pal.ComposerBG, pal.Background)
			}
			theme.SetTheme(pal)
			t.Cleanup(func() { theme.Set("default") })
			_, out := withKeys(t, "")
			s := screen{out: out, fd: -1, color: true, placeholder: "placeholder", composerFocus: true}
			if err := s.redraw(prompt, nil, 0, nil); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "placeholder") || !strings.Contains(out.String(), pal.ComposerFocusBG) {
				t.Fatalf("focused: %q", out.String())
			}
			out.Reset()
			if err := s.redraw(prompt, cellsFor("草稿"), 2, nil); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "草稿") {
				t.Fatalf("draft lost: %q", out.String())
			}
			out.Reset()
			s.composerFocus = false
			if err := s.redraw(prompt, nil, 0, nil); err != nil {
				t.Fatal(err)
			}
			if pal.ComposerBG == pal.ComposerFocusBG || !strings.Contains(out.String(), pal.ComposerBG) || !strings.Contains(out.String(), "placeholder") {
				t.Fatalf("unfocused: %q", out.String())
			}
		})
	}
}
func TestCursorLineOverridesEmbeddedBackground(t *testing.T) {
	row := highlightTranscriptRow("a\x1b[48;5;19mb\x1b[49m中\x1b[0mz", 10)
	for _, seq := range []string{"\x1b[48;5;19m", "\x1b[49m", "\x1b[0m"} {
		if !strings.Contains(row, seq+transcriptHighlightSeq()) {
			t.Fatalf("missing background after %q: %q", seq, row)
		}
	}
	if ansi.StringWidth(row) != 10 {
		t.Fatalf("width=%d", ansi.StringWidth(row))
	}
	cursor := documentCursorCell(row, 2, 10)
	if !strings.Contains(cursor, "\x1b[30;47m中\x1b[0m") || ansi.StringWidth(cursor) != 10 {
		t.Fatalf("cursor: %q width=%d", cursor, ansi.StringWidth(cursor))
	}
}
