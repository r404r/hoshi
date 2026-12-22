package terminal

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
)

// FullScreen owns an nvim-style full-window interface: the alternate screen,
// a background-filled surface, one header row, a scrolling body, the composer
// area and the pinned status bar. Rendering stays line based; callers keep
// writing ordinary text and the region writer keeps it inside the body.
type FullScreen struct {
	Out    io.Writer
	active bool
	width  int
	height int
	// Header returns one styled row for the top of the screen.
	Header func(width int) string
}

// Enter switches to the alternate screen filled with the theme background.
// It is safe to call once; Leave restores the terminal.
func (f *FullScreen) Enter() error {
	if f == nil || f.Out == nil || f.active {
		return nil
	}
	bg := themeBackground()
	var b strings.Builder
	// SGR mouse reporting lets the editor receive wheel events instead of
	// leaving them to the terminal emulator's scrollback.
	b.WriteString("\x1b[?25l\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1006h")
	if bg != "" {
		b.WriteString(bg)
	}
	b.WriteString("\x1b[2J\x1b[H")
	if bg != "" {
		b.WriteString("\x1b[0m")
	}
	if _, err := io.WriteString(f.Out, b.String()); err != nil {
		return err
	}
	f.active = true
	return nil
}

// Leave restores the primary screen and the default colors.
func (f *FullScreen) Leave() error {
	if f == nil || f.Out == nil || !f.active {
		return nil
	}
	f.active = false
	_, err := io.WriteString(f.Out, "\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[0m\x1b[r\x1b[?1049l\x1b[0 q\x1b[?25h")
	return err
}

// Active reports whether the alternate screen is in use.
func (f *FullScreen) Active() bool { return f != nil && f.active }

// PaintBackground refills the whole screen with the theme background. It runs
// after entering and on resize, before any text is drawn again.
func (f *FullScreen) PaintBackground() error {
	if !f.Active() {
		return nil
	}
	bg := themeBackground()
	var b strings.Builder
	b.WriteString("\x1b[0m")
	if bg == "" {
		b.WriteString("\x1b[2J")
	} else {
		b.WriteString(bg + "\x1b[2J\x1b[0m")
	}
	_, err := io.WriteString(f.Out, b.String())
	return err
}

// DrawHeader paints the top row. Called after every resize.
func (f *FullScreen) DrawHeader(width int) {
	if !f.Active() || f.Header == nil || width < 1 {
		return
	}
	line, _, _ := strings.Cut(f.Header(width), "\n")
	_, _ = fmt.Fprintf(f.Out, "\x1b[1;1H\x1b[2K%s", padRow(line, width))
}

// BackgroundWriter decorates a writer so every printed cell keeps the theme
// background: resets re-apply it, and rows pad with it to the full width.
func (f *FullScreen) BackgroundWriter(w io.Writer) io.Writer {
	if f == nil {
		return w
	}
	return &backgroundWriter{w: w}
}

type backgroundWriter struct {
	w io.Writer
}

func (b *backgroundWriter) Write(p []byte) (int, error) {
	pal := theme.Current()
	fg, bg := documentColors(pal, true)
	base := documentSGR(fg, bg)
	if base == "" || len(p) == 0 {
		return b.w.Write(p)
	}
	out := make([]byte, 0, len(p)+len(base)*2)
	out = append(out, base...)
	if pal.Name == "default" {
		out = restoreDocumentColors(out, p, fg, bg)
	} else {
		out = append(out, bytes.ReplaceAll(p, []byte("\x1b[0m"), []byte("\x1b[0m"+base))...)
	}
	_, err := b.w.Write(out)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// Translate terminal-default color resets back to the document colors. An
// explicit color later in the same SGR sequence still takes precedence.
func restoreDocumentColors(out, input []byte, fg, bg string) []byte {
	parser := ansi.GetParser()
	defer ansi.PutParser(parser)
	for {
		esc := bytes.IndexByte(input, '\x1b')
		if esc < 0 {
			return append(out, input...)
		}
		out = append(out, input[:esc]...)
		seq, _, n, _ := ansi.DecodeSequence(input[esc:], ansi.NormalState, parser)
		out = append(out, seq...)
		input = input[esc+n:]
		if !bytes.HasPrefix(seq, []byte("\x1b[")) || parser.Command() != 'm' {
			continue
		}
		params := parser.Params()
		resetFG, resetBG := len(params) == 0, len(params) == 0
		for i := 0; i < len(params); i++ {
			p := params[i].Param(0)
			switch {
			case p == 0:
				resetFG, resetBG = true, true
			case p == 39:
				resetFG = true
			case p == 49:
				resetBG = true
			case p >= 30 && p <= 38 || p >= 90 && p <= 97:
				resetFG = false
			case p >= 40 && p <= 48 || p >= 100 && p <= 107:
				resetBG = false
			}
			if p == 38 || p == 48 || p == 58 {
				var c color.Color
				i += max(0, ansi.ReadStyleColor(params[i:], &c)-1)
			}
			for params[i].HasMore() && i+1 < len(params) {
				i++
			}
		}
		if resetFG && fg != "" {
			out = append(out, "\x1b["+fg+"m"...)
		}
		if resetBG && bg != "" {
			out = append(out, "\x1b["+bg+"m"...)
		}
	}
}

// Write the completed frame as one terminal update. Terminals without
// synchronized-output support still receive only the final cell contents.
func writeSynchronizedFrame(out io.Writer, frame string) error {
	if frame == "" {
		return nil
	}
	_, err := io.WriteString(out, "\x1b[?2026h"+frame+"\x1b[?2026l")
	return err
}

// Replace the text first, then clear the unused tail. Clearing the whole row
// first briefly exposes a blank line during rapid repaints.
func writeVisibleRow(frame *strings.Builder, row string, width int, fg, bg string) {
	row = ansi.Truncate(row, width, "")
	background := documentSGR(fg, bg)
	frame.WriteString(background)
	if background != "" {
		row = string(restoreDocumentColors(nil, []byte(row), fg, bg))
	}
	frame.WriteString(row)
	frame.WriteString("\x1b[0m")
	if ansi.StringWidth(row) < width {
		frame.WriteString(background)
		frame.WriteString("\x1b[K")
	}
}

// Paint before erasing, while preserving the incoming attributes for the
// unused tail, just as an erase at the start of the row would have done.
func writePlainVisibleRow(frame *strings.Builder, row string, width int) {
	row = ansi.Truncate(row, width, "")
	used := ansi.StringWidth(row)
	if used >= width {
		frame.WriteString(row)
		return
	}
	frame.WriteString("\x1b7")
	frame.WriteString(row)
	frame.WriteString("\x1b8")
	if used > 0 {
		fmt.Fprintf(frame, "\x1b[%dC", used)
	}
	frame.WriteString("\x1b[K")
	// DECRC restored the incoming rendition for EL; replay the row's SGRs so
	// later rows inherit the same rendition as with erase-before-paint.
	input := []byte(row)
	parser := ansi.GetParser()
	defer ansi.PutParser(parser)
	for len(input) > 0 {
		esc := bytes.IndexByte(input, '\x1b')
		if esc < 0 {
			break
		}
		seq, _, n, _ := ansi.DecodeSequence(input[esc:], ansi.NormalState, parser)
		if n <= 0 {
			break
		}
		if bytes.HasPrefix(seq, []byte("\x1b[")) && parser.Command() == 'm' {
			frame.Write(seq)
		}
		input = input[esc+n:]
	}
}

// RegionWriter prints body text inside the scrolling region instead of at the
// composer. It repositions to the last body row on demand so output always
// lands above the composer.
type RegionWriter struct {
	w      io.Writer
	row    func() int
	resync bool
	closed bool
}

// NewRegionWriter wraps w; row reports the last body row each time it is asked.
func NewRegionWriter(w io.Writer, row func() int) *RegionWriter {
	return &RegionWriter{w: w, row: row, resync: true}
}

// Resync marks the cursor as possibly outside the body, for example after the
// composer was repainted.
func (r *RegionWriter) Resync() {
	if r != nil {
		r.resync = true
	}
}

func (r *RegionWriter) Write(p []byte) (int, error) {
	if r.resync && len(p) > 0 {
		if row := r.row(); row > 0 {
			if _, err := fmt.Fprintf(r.w, "\x1b[%d;1H", row); err != nil {
				return 0, err
			}
		}
		r.resync = false
	}
	return r.w.Write(p)
}

func themeBackground() string { return themeBackgroundSeq() }

// padRow fills a row with its background to the terminal width.
func padRow(line string, width int) string {
	highlight := themeBackground()
	if highlight == "" {
		return line + "\x1b[0m"
	}
	line = strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+highlight)
	if pad := width - visibleWidth(line); pad > 0 {
		line += strings.Repeat(" ", pad)
	}
	return highlight + line + "\x1b[0m"
}

func themeBackgroundSeq() string { return themeBackgroundFor(true) }

func themeBackgroundFor(fullscreen bool) string {
	return documentSGR(documentColors(theme.Current(), fullscreen))
}

func documentColors(pal theme.Theme, fullscreen bool) (fg, bg string) {
	if os.Getenv("NO_COLOR") != "" || (pal.Name == "default" && !fullscreen) {
		return "", ""
	}
	return pal.Foreground, pal.Background
}

func documentSGR(fg, bg string) string {
	if bg == "" && fg != "" {
		return "\x1b[" + fg + "m"
	}
	if bg == "" {
		return ""
	}
	if fg != "" {
		bg = fg + ";" + bg
	}
	return "\x1b[" + bg + "m"
}
