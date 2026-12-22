package terminal

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"strings"
	"testing"

	cvt "charm.land/cvt"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestWriteSynchronizedFrameKeepsVisibilityChangesInsideOneFrame(t *testing.T) {
	var out bytes.Buffer
	frame := "\x1b[?25l\x1b[1;1Hupdated row\x1b[?25h"
	if err := writeSynchronizedFrame(&out, frame); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "\x1b[?2026h"+frame+"\x1b[?2026l"; got != want {
		t.Fatalf("frame was not emitted atomically: %q", got)
	}
}

func TestVisibleRowRestoresBackgroundAfterStyledGutter(t *testing.T) {
	const bg = "\x1b[44m"
	var frame strings.Builder
	writeVisibleRow(&frame, "\x1b[31m 1 \x1b[0mtext\x1b[0m", 12, "", "44")
	want := bg + "\x1b[31m 1 \x1b[0m" + bg + "text\x1b[0m" + bg + "\x1b[0m" + bg + "\x1b[K"
	if got := frame.String(); got != want {
		t.Fatalf("row lost its background: got %q want %q", got, want)
	}
}

func TestVisibleRowRestoresOnlyResetColors(t *testing.T) {
	var frame strings.Builder
	row := "\x1b[31;45mred\x1b[49mstill-red\x1b[0;32mgreen\x1b[0;34;46mblue"
	writeVisibleRow(&frame, row, 80, "37", "44")
	for _, want := range []string{
		"\x1b[31;45mred\x1b[49m\x1b[44mstill-red",
		"\x1b[0;32m\x1b[44mgreen",
		"\x1b[0;34;46mblue",
	} {
		if !strings.Contains(frame.String(), want) {
			t.Errorf("missing %q in %q", want, frame.String())
		}
	}
}

func TestPlainVisibleRowPaintsBeforeErasingWithIncomingAttributes(t *testing.T) {
	for _, tc := range []struct {
		row   string
		width int
		want  string
	}{
		{"abc", 8, "\x1b7abc\x1b8\x1b[3C\x1b[K"},
		{"界a", 5, "\x1b7界a\x1b8\x1b[3C\x1b[K"},
		{"界a", 2, "界"},
		{"", 1, "\x1b7\x1b8\x1b[K"},
		{"\x1b[41mx\x1b[0m", 4, "\x1b7\x1b[41mx\x1b[0m\x1b8\x1b[1C\x1b[K\x1b[41m\x1b[0m"},
	} {
		var frame strings.Builder
		writePlainVisibleRow(&frame, tc.row, tc.width)
		if got := frame.String(); got != tc.want {
			t.Errorf("row %q width %d: got %q, want %q", tc.row, tc.width, got, tc.want)
		}
	}
}

func TestReserveKeepsComposerAndBodySeparate(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{}
	s := screen{out: &out, anchor: &a, bottom: func(int) []string { return []string{"status"} }, header: 1, composer: 4}
	if got := s.reserve(100, 30); got != 4 {
		t.Fatalf("composer rows = %d", got)
	}
	if a.topLines != 1 || a.composer != 4 || !strings.Contains(out.String(), "\x1b[2;25r") {
		t.Fatalf("region or anchors wrong: %q %+v", out.String(), a)
	}
	if s.BodyBottomRow() != 25 {
		t.Fatalf("body bottom = %d", s.BodyBottomRow())
	}
}

func TestComposerRepaintsUnchangedRowsWhenHeightChanges(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{active: true, width: 80, height: 24, lines: 1, composer: 1}
	s := screen{out: &out, fd: -1, anchor: &a, composer: 1, bottom: func(int) []string { return []string{"status"} }}
	one := cellsFor("first")
	if err := s.redraw(prompt, one, len(one), nil); err != nil {
		t.Fatal(err)
	}
	oldTop := a.height - a.lines - a.composer + 1
	out.Reset()
	two := cellsFor("first\nsecond")
	if err := s.redraw(prompt, two, len(two), nil); err != nil {
		t.Fatal(err)
	}
	newTop := a.height - a.lines - a.composer + 1
	if newTop != oldTop-1 || !strings.Contains(out.String(), fmt.Sprintf("\x1b[%d;1H\x1b[2K%sfirst", newTop, prompt)) {
		t.Fatalf("growing composer did not repaint unchanged first row: %q", out.String())
	}
	out.Reset()
	if err := s.redraw(prompt, one, len(one), nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), fmt.Sprintf("\x1b[%d;1H\x1b[2K%sfirst", oldTop, prompt)) {
		t.Fatalf("shrinking composer did not repaint: %q", out.String())
	}
}

func TestBackgroundWriterKeepsFillAfterResets(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	theme.SetTheme(theme.Blue())
	t.Cleanup(func() { theme.Set("default") })
	var buf bytes.Buffer
	fs := &FullScreen{}
	w := fs.BackgroundWriter(&buf)
	if _, err := w.Write([]byte("a\x1b[0mb")); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if !strings.HasPrefix(got, themeBlueBackground()) || strings.Count(got, themeBlueBackground()) != 2 {
		t.Fatalf("background not re-applied after reset: %q", got)
	}
	if strings.Contains(got, "\x1b[0m[0m") {
		t.Fatalf("reset sequence corrupted: %q", got)
	}
}

func TestDefaultFullscreenResetsRestoreDocumentColors(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	previous := theme.Current()
	t.Cleanup(func() { theme.SetTheme(previous) })
	theme.SetTheme(theme.Default())
	screen := cvt.NewEmulator(20, 2)
	screen.SetDefaultForegroundColor(color.RGBA{R: 21, G: 21, B: 21, A: 255})
	screen.SetDefaultBackgroundColor(color.RGBA{R: 238, G: 238, B: 238, A: 255})
	w := (&FullScreen{}).BackgroundWriter(screen)
	input := "A\x1b[31;44mB\x1b[mC\x1b[31;44mD\x1b[49mE\x1b[39mF\x1b[1;39;49mG\x1b[0;38;2;39;49;0mH\x1b[48;2;39;49;0mI"
	if n, err := io.WriteString(w, input); err != nil || n != len(input) {
		t.Fatalf("write = %d, %v", n, err)
	}
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{A: 255}
	custom := color.RGBA{R: 39, G: 49, A: 255}
	for _, want := range []struct {
		col    int
		fg, bg color.Color
	}{{0, white, black}, {2, white, black}, {4, screen.CellAt(3, 0).Style.Fg, black},
		{5, white, black}, {6, white, black}, {7, custom, black}, {8, custom, custom}} {
		cell := screen.CellAt(want.col, 0)
		if cell.Style.Fg == nil || cell.Style.Bg == nil || color.RGBAModel.Convert(cell.Style.Fg) != color.RGBAModel.Convert(want.fg) || color.RGBAModel.Convert(cell.Style.Bg) != color.RGBAModel.Convert(want.bg) {
			t.Errorf("%s: fg=%v bg=%v, want fg=%v bg=%v", cell.Content, cell.Style.Fg, cell.Style.Bg, want.fg, want.bg)
		}
	}
}

func TestDefaultFullscreenBackgroundRespectsNoColor(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.SetTheme(previous) })
	theme.SetTheme(theme.Default())
	t.Setenv("NO_COLOR", "1")
	if got := themeBackgroundSeq(); got != "" {
		t.Fatalf("full-screen colors with NO_COLOR: %q", got)
	}
}

func TestFullscreenEnablesAndRestoresMouseReporting(t *testing.T) {
	var out bytes.Buffer
	fs := &FullScreen{Out: &out}
	if err := fs.Enter(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\x1b[?1000h") || !strings.Contains(out.String(), "\x1b[?1006h") {
		t.Fatalf("mouse reporting not enabled on entry: %q", out.String())
	}
	if err := fs.Leave(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\x1b[?1000l") || !strings.Contains(out.String(), "\x1b[?1006l") {
		t.Fatalf("mouse reporting not restored on exit: %q", out.String())
	}
}

func TestRegionWriterResyncsToBodyBottom(t *testing.T) {
	var buf bytes.Buffer
	r := NewRegionWriter(&buf, func() int { return 25 })
	if _, err := r.Write([]byte("text\n")); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(buf.String(), "\x1b[25;1H") {
		t.Fatalf("body output not anchored: %q", buf.String())
	}
	buf.Reset()
	_, _ = r.Write([]byte("more\n"))
	if strings.HasPrefix(buf.String(), "\x1b[25;1H") {
		t.Fatal("region writer resynced twice in a row")
	}
}

func TestBodyBufferKeepsRecentRows(t *testing.T) {
	var sink bytes.Buffer
	b := NewBodyBuffer(&sink, 3)
	_, _ = b.Write([]byte("one\ntwo\n"))
	_, _ = b.Write([]byte("three\nfour\n"))
	rows := b.Rows(10)
	if strings.Join(rows, ",") != "two,three,four" {
		t.Fatalf("rows = %v", rows)
	}
	if !strings.Contains(sink.String(), "four") {
		t.Fatal("body text was not forwarded")
	}
}

func TestBackgroundWriterTracksThemeSwitchAndLength(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	theme.Set("default")
	t.Cleanup(func() { theme.Set("default") })
	var out bytes.Buffer
	w := (&FullScreen{}).BackgroundWriter(&out)
	theme.Set("blue")
	p := []byte("hello\x1b[0m")
	n, err := w.Write(p)
	if err != nil || n != len(p) || !strings.Contains(out.String(), "48;2;0;0;135") {
		t.Fatalf("write = %d, %v, %q", n, err, out.String())
	}
}

func TestFullscreenCompletionAboveCommandLine(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{}
	s := screen{out: &out, fd: -1, anchor: &a, composer: 1,
		bottom:      func(int) []string { return []string{"status"} },
		suggestions: []Completion{{Label: "/theme"}, {Label: "/settings"}}}
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "/theme") || strings.Contains(got, "╭") || a.composer != 3 || s.popupHeight != 0 {
		t.Fatalf("completion should use inline composer rows: %q anchor=%+v", got, a)
	}
}

func TestClosingCompletionRestoresCoveredTranscript(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{height: 30, lines: 1, active: true}
	restored := 0
	s := screen{out: &out, fd: -1, anchor: &a, composer: 1,
		bottom:      func(int) []string { return []string{"status"} },
		paintBody:   func() { restored++ },
		suggestions: []Completion{{Label: "/theme"}, {Label: "/settings"}}}
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	s.suggestions = nil
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	if restored != 2 || s.popupHeight != 0 || a.composer != 1 {
		t.Fatalf("closing completion did not repaint transcript: restored=%d popupHeight=%d", restored, s.popupHeight)
	}
}

func TestResizingCompletionRestoresUnderlyingFrameAndDraft(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{height: 30, lines: 1, active: true}
	s := screen{out: &out, fd: -1, anchor: &a, composer: 1,
		bottom:      func(int) []string { return []string{"status"} },
		paintBody:   func() { out.WriteString("RESTORE_FRAME") },
		suggestions: []Completion{{Label: "/one"}}}
	if err := s.redraw(prompt, cellsFor("draft"), len(cellsFor("draft")), nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	for i := 0; i < 12; i++ {
		s.suggestions = append(s.suggestions, Completion{Label: fmt.Sprintf("/command-%02d", i)})
	}
	if err := s.redraw(prompt, cellsFor("draft"), len(cellsFor("draft")), nil); err != nil {
		t.Fatal(err)
	}
	frame := out.String()
	marker := strings.LastIndex(frame, "RESTORE_FRAME")
	if marker < 0 || !strings.Contains(frame[marker:], "draft") {
		t.Fatalf("resized popup did not restore draft over the repainted frame: %q", frame)
	}
}

func TestFloatingSuggestionPopupOnlyRepaintsChangedRows(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{height: 30, lines: 1, active: true}
	s := screen{out: &out, fd: -1, anchor: &a, composer: 1, bottom: func(int) []string { return []string{"status"} }, suggestions: []Completion{{Label: "/one"}, {Label: "/two"}}}
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	first := out.Len()
	out.Reset()
	s.selected = 1
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	if out.Len() >= first {
		t.Fatalf("selection repaint rewrote full frame: %d >= %d; %q", out.Len(), first, out.String())
	}
}

func TestFloatingSuggestionPopupSizesToContentAndCapsWidth(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{height: 30, lines: 1, active: true}
	s := screen{out: &out, fd: -1, anchor: &a, composer: 1, color: true,
		bottom:      func(int) []string { return []string{"status"} },
		suggestions: []Completion{{Label: "/short tiny"}, {Label: "/a-very-long-command-name with a useful description"}}}
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	if s.popupWidth != 0 || s.popupHeight != 0 || !strings.Contains(out.String(), "/short") || strings.Contains(out.String(), "╭") {
		t.Fatalf("expected unboxed inline suggestions: %q", out.String())
	}
}

func TestFloatingSuggestionPopupScrollsAndClears(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{height: 20, lines: 1, active: true}
	s := screen{out: &out, fd: -1, anchor: &a, composer: 1, color: true, bottom: func(int) []string { return []string{"status"} }}
	for i := 0; i < 30; i++ {
		s.suggestions = append(s.suggestions, Completion{Label: fmt.Sprintf("/command-%02d Description", i)})
	}
	s.selected = 0
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	if s.menuRows != 5 || s.popupHeight != 0 {
		t.Fatalf("inline list should be capped at five rows: %d", s.menuRows)
	}
	s.selected = 29
	out.Reset()
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "/command-29") {
		t.Fatalf("inline list failed to follow selection: output=%q", out.String())
	}
	s.suggestions = nil
	out.Reset()
	if err := s.redraw(prompt, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	if s.popupHeight != 0 || !strings.Contains(out.String(), "\x1b[2K") {
		t.Fatalf("popup did not clear: %q", out.String())
	}
}

func themeBlueBackground() string {
	theme.SetTheme(theme.Blue())
	return themeBackgroundSeq()
}

func TestCompletionRestoresOnlyFootprintOnResizeAndClose(t *testing.T) {
	var out bytes.Buffer
	a := bottomAnchor{height: 30, lines: 1, active: true}
	type rect struct{ top, left, width, height int }
	var restored []rect
	s := screen{out: &out, fd: -1, anchor: &a, composer: 1,
		bottom:        func(int) []string { return []string{"status"} },
		restore:       func() { t.Fatal("completion must not clear the whole frame") },
		restoreRegion: func(top, left, width, height int) { restored = append(restored, rect{top, left, width, height}) },
		suggestions:   []Completion{{Label: "/one"}}}
	if err := s.redraw(prompt, cellsFor("draft"), 5, nil); err != nil {
		t.Fatal(err)
	}
	first := rect{s.popupTop, s.popupLeft, s.popupWidth, s.popupHeight}
	s.suggestions = append(s.suggestions, Completion{Label: "/two"})
	if err := s.redraw(prompt, cellsFor("draft"), 5, nil); err != nil {
		t.Fatal(err)
	}
	second := rect{s.popupTop, s.popupLeft, s.popupWidth, s.popupHeight}
	s.suggestions = nil
	if err := s.redraw(prompt, cellsFor("draft"), 5, nil); err != nil {
		t.Fatal(err)
	}
	if len(restored) != 0 || first.height != 0 || second.height != 0 || a.composer != 1 {
		t.Fatalf("inline completion unexpectedly used overlay restoration: %v", restored)
	}
}

func TestCompletionScrollbarTracksSelectionAndPreservesSGRReset(t *testing.T) {
	var out bytes.Buffer
	s := screen{out: &out, composer: 1, color: true}
	for i := 0; i < 30; i++ {
		s.suggestions = append(s.suggestions, Completion{Label: fmt.Sprintf("/cmd-%d", i)})
	}
	if err := s.drawPopup(nil, 80, 24); err != nil {
		t.Fatal(err)
	}
	first := scrollbarRows(s.popupRows)
	if len(first) == 0 || first[0] != 1 {
		t.Fatalf("first selection thumb should start at top border row: %v", first)
	}
	for _, row := range first {
		if !strings.HasSuffix(s.popupRows[row], "\x1b[0m") || !strings.Contains(s.popupRows[row], "\x1b[1;") {
			t.Fatalf("corrupt scrollbar reset or misaligned thumb: %q", s.popupRows[row])
		}
	}
	s.selected = len(s.suggestions) - 1
	if err := s.drawPopup(nil, 80, 24); err != nil {
		t.Fatal(err)
	}
	last := scrollbarRows(s.popupRows)
	if len(last) == 0 || last[len(last)-1] != len(s.popupRows)-2 {
		t.Fatalf("last selection thumb should end at bottom border row: rows=%v popup=%d", last, len(s.popupRows))
	}
	for _, row := range last {
		if !strings.HasSuffix(s.popupRows[row], "\x1b[0m") || !strings.Contains(s.popupRows[row], "\x1b[1;") {
			t.Fatalf("corrupt scrollbar reset or misaligned thumb: %q", s.popupRows[row])
		}
	}
}

func TestCompletionPopupUsesRoundedWhiteBorder(t *testing.T) {
	var out bytes.Buffer
	s := screen{out: &out, composer: 1, color: true}
	s.suggestions = []Completion{{Label: "/one"}, {Label: "/two"}}
	if err := s.drawPopup(nil, 80, 24); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.popupRows[0], "╭") || !strings.Contains(s.popupRows[len(s.popupRows)-1], "╰") {
		t.Fatalf("popup corners are not rounded: %#v", s.popupRows)
	}
	if !strings.Contains(s.popupRows[0], "\x1b[37;") {
		t.Fatalf("popup border should use white foreground: %q", s.popupRows[0])
	}
}

func scrollbarRows(rows []string) []int {
	var result []int
	for i, row := range rows {
		if strings.Contains(row, "█") {
			result = append(result, i)
		}
	}
	return result
}

func TestDocumentForegroundWithoutBackground(t *testing.T) {
	if got := documentSGR("38;2;1;2;3", ""); got != "\x1b[38;2;1;2;3m" {
		t.Fatalf("transparent background lost foreground: %q", got)
	}
	if got := documentSGR("", ""); got != "" {
		t.Fatalf("unexpected escape: %q", got)
	}
}

func TestExternalDocumentRespectsNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	pal := theme.Blue()
	pal.Name = "external"
	if fg, bg := documentColors(pal, true); fg != "" || bg != "" {
		t.Fatal(fg, bg)
	}
}
