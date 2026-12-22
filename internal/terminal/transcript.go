package terminal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
	"github.com/rivo/uniseg"
	"golang.org/x/term"
)

// BrowserPolicy describes navigation bindings supplied by a browser plugin manifest.
// Actions: quit, up, down, page-up, page-down, top, bottom, left, right, home, end, export.
type BrowserPolicy struct {
	Bindings map[string]string `json:"bindings"`
}

func readOnlyComposerLine(prefix, notice string, width int, color bool) string {
	line := truncatePlain(prefix+singleLine(notice), max(0, width-1))
	if color && line != "" && theme.Current().Muted != "" {
		return "\x1b[" + theme.Current().Muted + "m" + line + "\x1b[39m"
	}
	return line
}

// ParseBrowserPolicy decodes manifest behavior data without granting it terminal ownership.
func ParseBrowserPolicy(data []byte) (BrowserPolicy, error) {
	var p BrowserPolicy
	if err := json.Unmarshal(data, &p); err != nil {
		return BrowserPolicy{}, err
	}
	if len(p.Bindings) == 0 {
		return BrowserPolicy{}, errors.New("browser policy has no bindings")
	}
	for key, action := range p.Bindings {
		if len([]rune(key)) != 1 || !validBrowserAction(action) {
			return BrowserPolicy{}, fmt.Errorf("invalid browser binding %q: %q", key, action)
		}
	}
	return p, nil
}

// DefaultBrowserPolicy provides built-in Vim-style transcript navigation.
func DefaultBrowserPolicy() BrowserPolicy {
	return BrowserPolicy{Bindings: map[string]string{
		"q": "quit", "i": "quit", "I": "quit", "a": "quit", "A": "quit", "o": "quit", "O": "quit",
		"k": "up", "j": "down", "K": "page-up", "J": "page-down", "v": "visual", "y": "copy",
		"g": "top", "G": "bottom", "h": "left", "l": "right",
		"0": "home", "$": "end", "e": "export",
	}}
}

func validBrowserAction(action string) bool {
	switch action {
	case "quit", "browse", "up", "down", "page-up", "page-down", "top", "bottom", "left", "right", "home", "end", "export", "visual", "copy":
		return true
	}
	return false
}

type transcriptView struct {
	rows                        []string
	row, column, preferred, top int
	policy                      BrowserPolicy
	visual                      bool
	visualLine                  bool
	selectionActive             bool
	visualStart                 int
	visualColumn                int
	mouseRow, mouseColumn       int
	viewportDetached            bool
	cursorActive                bool
	followLatest                bool
	newRowsBelow                int
	fullscreenReading           bool
	focusedReading              bool
	command                     *commandLine
	searchQuery                 string
	searchEditing               bool
	searchBackward              bool
	searchIndex                 int
	countPrefix                 int
	messageSpans                []transcriptSpan
	messageIndex                int
	messageActive               bool
}

// Wheel scrolling keeps the cursor at its screen position in normal reading.
// Visual selection stays anchored to document rows while its viewport moves.
func (v *transcriptView) scrollViewport(lines, visible int) {
	oldTop := v.top
	v.top = max(0, min(v.top+lines, len(v.rows)-visible))
	if v.visual {
		v.viewportDetached = true
		return
	}
	// A streaming reply can leave the document cursor outside the current
	// viewport. Re-anchor to its nearest visible edge before following the wheel.
	position := min(max(0, v.row-oldTop), max(0, visible-1))
	v.row = min(v.top+position, max(0, len(v.rows)-1))
	v.messageActive = false
	v.viewportDetached = false
	if len(v.rows) > 0 {
		v.move(keyIgnore, "", 1)
	}
}

// wheelRunLimit bounds additional same-direction packets. Leave packets after
// the reader's exit boundary for the next input owner.
func (v *transcriptView) wheelRunLimit(k key, visible int, exitAtLatest bool) int {
	const maxExtra = 24
	if k != keyWheelDown || !exitAtLatest {
		return maxExtra
	}
	remaining := max(0, len(v.rows)-visible) - v.top
	return min(maxExtra, max(0, (remaining-1)/3))
}

// enableReaderMouse scopes mouse reporting to interactive input in the primary
// screen. A nested reader shares the outer editor's reporting session.
func (e *Editor) enableReaderMouse() func() {
	if e.InAltScreen || e.readerMouse || e.BrowserPolicy == nil || e.Transcript == nil {
		return func() {}
	}
	e.readerMouse = true
	_, _ = io.WriteString(e.out, "\x1b[?1000h\x1b[?1002h\x1b[?1006h")
	return func() {
		_, _ = io.WriteString(e.out, "\x1b[?1006l\x1b[?1002l\x1b[?1000l")
		e.readerMouse = false
	}
}

func (e *Editor) startsReading(k key, menu bool) bool {
	switch k {
	case 0x1b:
		return !menu
	case keyWheelUp:
		return !e.wheelScrollInterrupted(k)
	case keyPageUp, keyPageDown:
		return !menu
	case keyCtrlUp, keyCtrlDown:
		return true
	}
	return false
}

func readerKey(k key) key {
	switch k {
	case keyCtrlUp:
		return keyUp
	case keyCtrlDown:
		return keyDown
	}
	return k
}

// viewportProgress measures the top of the viewport against its scrollable range.
func viewportProgress(top, visible, total int) int {
	maxTop := max(0, total-max(1, visible))
	if maxTop == 0 {
		return 100
	}
	return int(int64(min(max(0, top), maxTop)) * 100 / int64(maxTop))
}

// scrollbarThumb follows the viewport and caps short-document thumbs like Satellite.
func scrollbarThumb(top, visible, total int) (int, int) {
	if visible < 1 || total <= visible {
		return 0, 0
	}
	height := max(1, min(max(3, visible/4), visible*visible/total))
	start := (visible - height) * min(max(0, top), total-visible) / (total - visible)
	return start, height
}

// scrollbarTop maps the dragged thumb position back to a document offset.
func scrollbarTop(pointer, grab, visible, total int) int {
	_, height := scrollbarThumb(0, visible, total)
	travel := visible - height
	if height == 0 || travel <= 0 {
		return 0
	}
	position := min(max(0, pointer-grab), travel)
	return int((int64(position)*int64(total-visible) + int64(travel)/2) / int64(travel))
}

func (v *transcriptView) atLatest(visible int) bool {
	return v.top >= max(0, len(v.rows)-visible)
}

func (v *transcriptView) move(k key, text string, page int) bool {
	action := ""
	switch k {
	case 0x1b, 3, '\r', '\n', keyNewline:
		action = "quit"
	case keyUp:
		action = "up"
	case keyDown:
		action = "down"
	case keyPageUp:
		action = "page-up"
	case keyPageDown:
		action = "page-down"
	case keyLeft:
		action = "left"
	case keyRight:
		action = "right"
	case keyHome:
		action = "home"
	case keyEnd:
		action = "end"
	case keyText:
		switch text {
		case "i", "I", "a", "A", "o", "O":
			action = "quit"
		default:
			action = v.policy.Bindings[text]
		}
	}
	step := 0
	count := effectiveCount(v.countPrefix)
	if k != keyIgnore {
		v.countPrefix = 0
	}
	switch action {
	case "quit", "export", "browse", "copy":
		return false
	case "up":
		step = -count
	case "down":
		step = count
	case "page-up":
		step = -page * count
		v.top += step
	case "page-down":
		step = page * count
		v.top += step
	case "top":
		step = -v.row
	case "bottom":
		step = len(v.rows) - 1 - v.row
	case "left":
		v.preferred = max(0, v.column-count)
	case "right":
		v.preferred = v.column + count
	case "home":
		v.preferred = 0
	case "end":
		v.preferred = ansi.StringWidth(v.rows[v.row])
	}
	v.row = max(0, min(len(v.rows)-1, v.row+step))
	line := ansi.Strip(v.rows[v.row])
	limit := v.preferred
	movingRight := action == "right"
	g := uniseg.NewGraphemes(line)
	col := 0
	v.column = 0
	for g.Next() {
		if movingRight && col >= limit {
			v.column = col
			break
		}
		if !movingRight && col > limit {
			break
		}
		v.column = col
		col += g.Width()
	}
	if action == "left" || action == "home" || action == "end" || action == "right" {
		v.preferred = v.column
	}
	return true
}

// BrowseTranscript opens the read-only conversation browser outside an input prompt.
func (e *Editor) BrowseTranscript(transcript func(int) string) (err error) {
	if e.in == nil || transcript == nil || e.BrowserPolicy == nil {
		return errors.New("conversation browser unavailable")
	}
	fd := int(e.in.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("conversation browser requires an interactive terminal")
	}
	// Standalone callers (notably /resume after its selector exits) arrive in
	// cooked mode. The input editor already owns raw mode when it opens the
	// browser through Esc, but a selected Hoshi/Pi session does not.
	state, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, term.Restore(fd, state)) }()
	e.input.fd = fd
	e.input.alt = false
	previous, export, focused := e.Transcript, e.TranscriptExport, e.FocusedTranscript
	e.Transcript, e.TranscriptExport, e.FocusedTranscript = transcript, nil, nil
	defer func() { e.Transcript, e.TranscriptExport, e.FocusedTranscript = previous, export, focused }()
	return e.browseTranscript(fd)
}

type busyPauseError struct{ request BusyPause }

func (e busyPauseError) Error() string { return errBusyBrowserPaused.Error() }
func (e busyPauseError) Unwrap() error { return errBusyBrowserPaused }

var errBusyBrowserPaused = errors.New("busy conversation browser paused for a prompt")

// The full-screen reader borrows the chat body; the inline reader uses a
// temporary alternate buffer so it does not disturb the inline draft.
func (e *Editor) browseTranscript(fd int) error {
	return e.browseTranscriptUntil(fd, nil, nil, nil, keyIgnore, nil)
}

func (e *Editor) browseTranscriptUntil(fd int, pause <-chan BusyPause, stop <-chan struct{}, interrupt func(), initial key, resizeComposer func() error) (err error) {
	if e.BrowserPolicy == nil || e.Transcript == nil {
		return errors.New("conversation browser unavailable")
	}
	// Inline browsing temporarily switches screens. Never pop the primary
	// keyboard stack from the alternate screen (or vice versa).
	if !e.InAltScreen && e.activeScreen != nil && e.input.keyboard != nil {
		e.input.keyboard.Stop()
		defer func() {
			if err == nil {
				e.input.keyboard.Start()
			}
		}()
	}
	var readerWidth int
	restoreMouse := func() {}
	resumingReader := e.resumeReader != nil && e.InAltScreen
	var viewState *transcriptView
	fullscreenReading := false
	focusedReading := false
	originalTranscript := e.Transcript
	defer func() { e.Transcript = originalTranscript }()
	restoreReaderChrome := func() error {
		if !e.InAltScreen || resizeComposer == nil {
			return nil
		}
		if e.activeScreen != nil {
			e.activeScreen.composerRows = nil
		}
		return resizeComposer()
	}
	defer func() {
		if e.contextPopupHeight > 0 {
			e.closeContextPopup()
			err = errors.Join(err, restoreReaderChrome())
		}
		e.contextReader = false
		if fullscreenReading || (viewState != nil && (viewState.command != nil || viewState.searchEditing || viewState.searchQuery != "")) {
			err = errors.Join(err, restoreReaderChrome())
		}
		if e.resumeReader != nil && e.InAltScreen {
			return
		}
		width := widthForTranscript(e.displayFD())
		if readerWidth > 0 {
			width = readerWidth
		}
		if focusedReading && e.resumeReader == nil && viewState != nil && width > 0 {
			viewState.remapRows(transcriptRows(originalTranscript(width), width))
		}
		if e.ModalEditing && viewState != nil && viewState.cursorActive && viewState.row >= 0 && e.SaveTranscriptCursor != nil {
			e.SaveTranscriptCursor(width, viewState.row, viewState.column)
		}
		if viewState != nil && e.TranscriptPosition != nil {
			if viewState.followLatest {
				e.TranscriptPosition(-1)
			} else {
				e.TranscriptPosition(viewState.top)
			}
		}
		e.readingProgress.Store(0)
		e.input.alt = false
		if e.OnBrowseMode != nil {
			e.OnBrowseMode(false)
		}
		if e.InAltScreen {
			e.PaintBottom()
		}
		var restore error
		if !e.InAltScreen {
			_, restore = io.WriteString(e.out, "\x1b[?1049l")
		} else if !e.anchor.active && e.RestoreFrame != nil {
			e.RestoreFrame()
		}
		if !e.InAltScreen && e.anchor.active {
			// DECSTBM can be shared by the main and alternate buffers.
			_, margin := fmt.Fprintf(e.out, "\x1b7\x1b[%d;%dr\x1b8", e.anchor.topLines+1, e.anchor.height-e.anchor.lines-e.anchor.composer)
			restore = errors.Join(restore, margin)
		}
		restoreMouse()
		if e.InAltScreen && e.anchor.active && e.activeScreen != nil {
			s := e.activeScreen
			_, cursor := fmt.Fprintf(e.out, "\x1b[%d;%dH", e.RegionBottom()+1+s.row, 1+s.col)
			restore = errors.Join(restore, cursor)
		}
		cursor := "\x1b[5 q\x1b[?25h"
		if e.ModalEditing {
			cursor = "\x1b[6 q\x1b[?25h"
		}
		if stop != nil && e.InAltScreen {
			cursor = "\x1b[?25l"
		}
		_, cursorStyle := io.WriteString(e.out, cursor)
		err = errors.Join(err, restore, cursorStyle)
	}()
	// Hide before switching screens so the initial cursor position cannot flash.
	if !resumingReader {
		enter := "\x1b[?25l\x1b[?1049h\x1b[?25l\x1b[r"
		if e.InAltScreen {
			enter = "\x1b[?25l"
		}
		if _, err = io.WriteString(e.out, enter); err != nil {
			return err
		}
	}
	restoreMouse = e.enableReaderMouse()
	_, _ = io.WriteString(e.out, "\x1b[2 q")
	if e.OnBrowseMode != nil {
		e.OnBrowseMode(true)
	}
	v := transcriptView{row: -1, policy: *e.BrowserPolicy}
	if e.resumeReader != nil {
		v = *e.resumeReader
		e.resumeReader = nil
		fullscreenReading, focusedReading = v.fullscreenReading, v.focusedReading
		if focusedReading && e.FocusedTranscript != nil {
			e.Transcript = e.FocusedTranscript
		}
	}
	viewState = &v
	var width, previousTop int
	var gutterRows map[int][]string
	var gutterSource *string
	var gutterSourceWidth int
	var previous []string
	var previousGeneration uint64
	var scrollbarActive, scrollbarDragging bool
	var scrollbarGrab int
	var cornerHits []cornerHit
	menu := leaderState{open: e.OpenCommandMenu && e.hasLeaderMenu()}
	e.OpenCommandMenu = false
	readerPopup := screen{out: e.out, fd: e.displayFD(), color: e.Color, popupRight: true, popupTitle: " SPC · Commands "}
	var pendingMotion string
	readOnlyComposer := stop == nil && resizeComposer == nil && e.ReadOnlyComposer != ""
	composerFocused := false
	previousComposerFocused := false
	composer := e.readOnlyDraft
	defer func() { e.readOnlyDraft = composer }()
	preferredColumn := -1
	if e.InAltScreen && e.activeScreen != nil {
		if err := e.activeScreen.clearPopup(); err != nil {
			return err
		}
	}

	lastTranscriptRefresh := time.Now()
redraw:
	for {
		if stop != nil && e.BusyMenuPending != nil && e.BusyMenuPending() {
			return nil
		}
		select {
		case <-stop:
			v.fullscreenReading, v.focusedReading = fullscreenReading, focusedReading
			e.resumeReader = &v
			return nil
		default:
		}
		w, height := e.Size()
		var footer []string
		if !fullscreenReading && !e.InAltScreen && e.bottom != nil && height >= 3 {
			footer = e.bottom(w)
			if len(footer) >= height-1 {
				footer = nil
			}
		}
		topRows, bodyRows := 0, height-len(footer)
		ownsComposer := readOnlyComposer && e.InAltScreen && !fullscreenReading
		if e.InAltScreen && !fullscreenReading {
			if s := e.activeScreen; resizeComposer != nil && s != nil && (s.lastWidth != w || s.lastHeight != height) {
				if err := resizeComposer(); err != nil {
					return err
				}
			}
			if ownsComposer && (e.anchor.width != w || e.anchor.height != height) {
				e.PaintBottom()
			}
			if top, bottom := e.BodyRegion(); top > 0 && bottom >= top {
				if ownsComposer {
					// Use the reserved composer rows so the prompt meets the footer.
					bottom += e.anchor.composer
				}
				topRows, bodyRows = top-1, min(height, bottom)-top+1
			} else if e.ComposerRows > 0 && !ownsComposer {
				bodyRows = height - e.ComposerRows
			}
			bodyRows = max(1, bodyRows)
		}
		composerRows, composerRow, composerCol := layout(prompt, composer.cells, composer.pos, max(1, w), nil)
		composerHeight := 0
		if readOnlyComposer && bodyRows > 1 {
			composerHeight = min(len(composerRows), 6, bodyRows-1)
		}
		visible := bodyRows - composerHeight
		editing := v.command != nil || v.searchEditing
		searchShown := editing || v.searchQuery != ""
		if (searchShown && fullscreenReading || readOnlyComposer && editing) && visible > 1 {
			visible--
		}
		if !e.InAltScreen && !fullscreenReading && visible > 1 {
			visible--
		}
		contentWidth := w
		gutterWidth := 0
		if !e.HideScrollbar && w >= 8 {
			contentWidth-- // Reserve the last column for the transcript scrollbar.
		}
		if e.RelativeLineNumbers && w >= 20 {
			var source *string
			if len(v.rows) > 0 {
				source = &v.rows[0]
			}
			if gutterSource != source || gutterSourceWidth != width {
				gutterRows = nil
				gutterSource, gutterSourceWidth = source, width
			}
			if gutterRows == nil {
				gutterRows = make(map[int][]string)
				if source != nil {
					gutterRows[width] = v.rows
				}
			}
			contentWidth, gutterWidth = relativeContentWidth(contentWidth, func(w int) int {
				rows, ok := gutterRows[w]
				if !ok {
					rows = e.transcriptRows(w)
					gutterRows[w] = rows
				}
				return len(rows)
			})
		}
		if width != contentWidth {
			previous = nil
			width = contentWidth
			readerWidth = width
			previousRows := len(v.rows)
			if rows, ok := gutterRows[width]; ok && e.RelativeLineNumbers {
				v.rows = rows
			} else {
				v.rows = e.transcriptRows(width)
			}
			if len(v.rows) > 0 {
				gutterSource, gutterSourceWidth = &v.rows[0], width
			}
			v.messageSpans = transcriptMessageSpans(v.rows)
			if v.row < 0 {
				if e.ModalEditing && len(v.rows) == 1 && strings.TrimSpace(ansi.Strip(v.rows[0])) == "" {
					v.cursorActive = true
				}
				entry := len(v.rows) - 1
				if e.TranscriptEntryRow != nil {
					if anchor := e.TranscriptEntryRow(width, visible); anchor >= 0 {
						entry = anchor
					}
				}
				v.row = min(max(0, entry), len(v.rows)-1)
				v.top = max(0, v.row-visible+1)
				v.followLatest = v.top+visible >= len(v.rows)
				if e.ModalEditing && e.TranscriptCursor != nil {
					if row, column, ok := e.TranscriptCursor(width); ok {
						v.row = min(max(0, row), len(v.rows)-1)
						v.cursorActive = true
						v.preferred = column
						v.viewportDetached = v.row < v.top || v.row >= v.top+visible
					}
				}

			} else if v.followLatest {
				if !e.ModalEditing {
					v.row = len(v.rows) - 1
				}
				v.top = max(0, len(v.rows)-visible)
				if e.ModalEditing {
					v.viewportDetached = v.row < v.top
				}
			} else {
				v.row = min(v.row, len(v.rows)-1)
				v.top = min(v.top, max(0, len(v.rows)-visible))
			}
			v.row = min(v.row, len(v.rows)-1)
			v.move(keyIgnore, "", 1)
			if initial == keyPageUp || initial == keyPageDown || initial == keyCtrlUp || initial == keyCtrlDown {
				v.move(readerKey(initial), "", max(1, visible-1))
				v.followLatest = false
			} else if initial == keyWheelUp {
				v.scrollViewport(-3, visible)
				v.followLatest = v.atLatest(visible)
			}
			initial = keyIgnore
			if previousRows > 0 && len(v.rows) > previousRows && !v.followLatest {
				v.newRowsBelow += len(v.rows) - previousRows
			}
		}
		clampTranscriptViewport(&v, visible)
		progress := viewportProgress(v.top, visible, len(v.rows))
		if e.readingProgress.Swap(int32(progress+1)) != int32(progress+1) && e.InAltScreen && !fullscreenReading {
			e.PaintBottom()
		}
		matches := transcriptMatches(v.rows, v.searchQuery)
		var frame strings.Builder
		frame.WriteString("\x1b[?25l")
		lines := make([]string, bodyRows)
		for i, row := range v.rows[v.top:min(v.top+visible, len(v.rows))] {
			absolute := v.top + i
			if e.mouseSelecting || v.selectionActive {
				row = highlightSelection(row, absolute, e.mouseStartRow, e.mouseStartCol, v.mouseRow, v.mouseColumn)
			} else if v.visual {
				start, startColumn, end, endColumn := v.visualBounds()
				row = highlightSelection(row, absolute, start, startColumn, end, endColumn)
			}

			if v.messageActive && v.messageIndex >= 0 && v.messageIndex < len(v.messageSpans) {
				span := v.messageSpans[v.messageIndex]
				if absolute >= span.start && absolute < span.end {
					if e.Color {
						row = highlightTranscriptRow(row, width)
					} else {
						row = "> " + row
					}
				}
			}
			rowHighlighted := absolute == v.row && (!e.ModalEditing || v.cursorActive) && !v.visual && !v.selectionActive && !v.messageActive && !e.mouseSelecting && !v.viewportDetached && e.Color
			if rowHighlighted {
				row = highlightTranscriptRow(row, width)
			}
			if hits, first := searchRowMatches(matches, absolute); len(hits) != 0 {
				row = highlightSearch(row, hits, first, len(matches), contentWidth, e.Color)
			}
			if e.ModalEditing && v.cursorActive && absolute == v.row && !e.mouseSelecting && !editing {
				row = documentCursorCell(row, searchScreenColumn(matches, absolute, v.column, contentWidth), contentWidth)
			}
			if gutterWidth > 0 {
				gutter := renderRelativeLineNumber(absolute, v.row, gutterWidth, e.Color)
				if rowHighlighted {
					gutter = highlightTranscriptRow(gutter, gutterWidth)
				}
				row = gutter + row
			}
			lines[i] = row
		}
		if gutterWidth > 0 {
			for i := min(len(v.rows)-v.top, visible); i < visible; i++ {
				lines[i] = renderLineNumberMarker("~", gutterWidth, e.Color)
			}
		}
		var badges []CornerBadge
		if readOnlyComposer {
			badges = append(badges, CornerBadge{Text: e.ReadOnlyComposer, Persistent: true})
		}
		if v.newRowsBelow > 0 && !v.followLatest && e.TranscriptLiveHint != nil {
			badges = append(badges, CornerBadge{
				Text:       e.TranscriptLiveHint(v.newRowsBelow),
				Persistent: true,
				Action:     "follow",
			})
		}
		if toast, ok := e.ActiveToast(); ok {
			badges = append(badges, toast)
		}
		cornerRight := w
		if !e.HideScrollbar && w >= 8 {
			cornerRight = w - 1
		}
		cornerHits = applyCornerBadges(lines[:visible], badges, cornerRight, e.Color, themeBackgroundFor(e.InAltScreen))
		// Transcript rows reserve the final column for the scrollbar.
		barStart, barHeight := scrollbarThumb(v.top, visible, len(v.rows))
		if e.HideScrollbar || w < 8 {
			barHeight = 0
		}
		scrollbarActive = barHeight > 0
		if barHeight > 0 {
			for i := 0; i < visible; i++ {
				glyph, style := "░", theme.Current().ScrollbarTrackBG
				if i >= barStart && i < barStart+barHeight {
					glyph, style = "█", theme.Current().ScrollbarThumbBG
				}
				if e.Color && style != "" {
					glyph = "\x1b[0;" + style + "m \x1b[0m"
				}
				lines[i] = ansi.Cut(lines[i], 0, w-1)
				lines[i] += strings.Repeat(" ", max(0, w-1-ansi.StringWidth(lines[i]))) + glyph
			}
		}
		composerTop := max(0, composerRow-composerHeight+1)
		for i := 0; i < composerHeight; i++ {
			line := composerRows[composerTop+i]
			if composerTop+i == 0 && e.Color && strings.HasPrefix(line, prompt) {
				line = "\x1b[" + theme.Current().Prompt + "m" + prompt + "\x1b[39m" + line[len(prompt):]
			}
			lines[bodyRows-composerHeight+i] = line
		}
		lines = append(lines, footer...)
		if menu.open {
			menu.prepare(e, &readerPopup, stop != nil)
			// The final row diff restores the old footprint automatically.
			readerPopup.restoreRegion = func(_, _, _, _ int) {}
			readerPopup.paintOverlay = func(top, left int, rows []string) {
				for i, overlay := range rows {
					index := top + i - topRows - 1
					if overlay != "" && index >= 0 && index < len(lines) {
						lines[index] = composeOverlayRow(lines[index], overlay, left, w, themeBackgroundFor(e.InAltScreen))
					}
				}
			}
			if err := readerPopup.drawPopup(nil, w, topRows+bodyRows); err != nil {
				return err
			}
		}
		// A composer tick can clear the screen without changing transcript rows.
		generation := e.FrameInvalidation
		if generation != previousGeneration || composerFocused != previousComposerFocused {
			previous = nil
			previousComposerFocused = composerFocused
		}
		for i, line := range lines {
			if previousTop != topRows || len(previous) != len(lines) || previous[i] != line {
				if e.InAltScreen {
					fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[0m", topRows+i+1)
					fg, bg := documentColors(theme.Current(), true)
					if e.Color && readOnlyComposer && i >= bodyRows-composerHeight && i < bodyRows {
						composerBG := theme.Current().ComposerBG
						if composerFocused {
							composerBG = theme.Current().ComposerFocusBG
						}
						if composerBG != "" {
							fg, bg = "", composerBG
						}
					}
					writeVisibleRow(&frame, line, w, fg, bg)
				} else {
					fmt.Fprintf(&frame, "\x1b[%d;1H", topRows+i+1)
					writePlainVisibleRow(&frame, line, w)
				}
			}
		}
		searchRow := height
		if readOnlyComposer {
			searchRow = topRows + max(1, bodyRows-composerHeight)
		} else if e.InAltScreen && !fullscreenReading && e.ComposerRows > 0 {
			searchRow = min(height, topRows+bodyRows+1)
		}
		if v.searchEditing || (v.searchQuery != "" && (!e.InAltScreen || fullscreenReading)) {
			count := 0
			if len(matches) > 0 {
				count = min(max(0, v.searchIndex), len(matches)-1) + 1
			}
			prefix := "/"
			if v.searchBackward {
				prefix = "?"
			}
			status := fmt.Sprintf("%s%s  %d/%d", prefix, v.searchQuery, count, len(matches))
			status = truncatePlain(singleLine(status), max(0, w-1))
			fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[2K%s", searchRow, status)
		}
		if !fullscreenReading && !e.InAltScreen && e.top != nil {
			appendTopOverlay(&frame, e.top(w), w, height)
		}
		if !v.searchEditing && v.searchQuery == "" && !e.ModalEditing {
			label := e.ReadingLabel
			if label == "" {
				label = "READ"
			}
			badge := ansi.Truncate(" -- "+singleLine(label)+" -- ", max(0, w-1), "…")
			style := ""
			if e.Color {
				style = "\x1b[" + theme.Current().BadgeFG + ";" + theme.Current().BadgeBG + "m"
			}
			fmt.Fprintf(&frame, "\x1b7\x1b[%d;1H%s%s\x1b[0m\x1b8", height, style, badge)
		}
		if v.command != nil {
			line, col := v.command.render(w)
			fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[2K%s\x1b[%d;%dH\x1b[6 q\x1b[?25h", searchRow, line, searchRow, col)
		} else if v.searchEditing {
			fmt.Fprintf(&frame, "\x1b[%d;%dH\x1b[6 q\x1b[?25h", searchRow, min(w, 2+visibleWidth(v.searchQuery)))
		} else if composerFocused && composerHeight > 0 && !menu.open {
			fmt.Fprintf(&frame, "\x1b[%d;%dH\x1b[6 q\x1b[?25h", topRows+bodyRows-composerHeight+composerRow-composerTop+1, min(w, composerCol+1))
		} else if !e.ModalEditing && v.row >= v.top && v.row < v.top+visible {
			fmt.Fprintf(&frame, "\x1b[%d;%dH\x1b[2 q\x1b[?25h", topRows+v.row-v.top+1, min(w, gutterWidth+searchScreenColumn(matches, v.row, v.column, contentWidth)+1))
		} else {
			frame.WriteString("\x1b[?25l")
		}

		if err = writeSynchronizedFrame(e.out, frame.String()); err != nil {
			return err
		}
		previous, previousTop, previousGeneration = lines, topRows, generation
		// Refresh a resized viewport before interpreting mouse coordinates.
		// Waiting directly for a key can otherwise leave the old-sized frame
		// on screen until the first click, making that click target stale rows.
		if fd >= 0 {
			for e.input.r.Buffered() == 0 {
				select {
				case <-stop:
					v.fullscreenReading, v.focusedReading = fullscreenReading, focusedReading
					e.resumeReader = &v
					return nil
				case request := <-pause:
					if request.Paused {
						return busyPauseError{request}
					}
					if request.Ack != nil {
						close(request.Ack)
					}
				default:
				}
				ready, waitErr := waitTerminalInput(fd, 75*time.Millisecond)
				if waitErr != nil {
					return waitErr
				}
				newWidth, newHeight := e.Size()
				if newWidth != w || newHeight != height {
					previous = nil
					continue redraw
				}
				if ready {
					break
				}
				if stop == nil && !e.LiveTranscript && e.OnThemeTick != nil && e.OnThemeTick() {
					previous = nil
					continue redraw
				}
				if (stop != nil || e.LiveTranscript) && time.Since(lastTranscriptRefresh) >= 120*time.Millisecond {
					lastTranscriptRefresh = time.Now()
					// The busy composer owns the spinner; the NORMAL reader must
					// tick it even when transcript text is unchanged. Redraw the
					// reader afterwards to restore its cursor and any popup.
					if e.InAltScreen && resizeComposer != nil {
						if err := resizeComposer(); err != nil {
							return err
						}
					} else if e.OnThemeTick != nil && e.OnThemeTick() {
						// A standalone reader has no composer callback to consume
						// control events. Its previous frame may have been cleared.
						previous = nil
						gutterRows = nil
						continue redraw
					}
					rows := e.transcriptRows(width)
					// A different width may change even when these rows do not.
					gutterRows = nil
					if !slices.Equal(rows, v.rows) {
						previousRows := len(v.rows)
						v.rows = rows
						v.messageSpans = transcriptMessageSpans(rows)
						if v.followLatest {
							if !e.ModalEditing {
								v.row = len(v.rows) - 1
							}
							v.top = max(0, len(v.rows)-visible)
							if e.ModalEditing {
								v.viewportDetached = v.row < v.top
							}
							v.newRowsBelow = 0
						} else {
							v.row = min(v.row, len(v.rows)-1)
							v.top = min(v.top, max(0, len(v.rows)-visible))
							if len(v.rows) > previousRows {
								v.newRowsBelow += len(v.rows) - previousRows
							}
						}
						continue redraw
					}
					if e.InAltScreen && resizeComposer != nil {
						if fullscreenReading {
							previous = nil
						}
						continue redraw
					}
				}
			}
		}
		k, text, readErr := e.input.nextRaw()
		if readErr != nil {
			return readErr
		}
		if k == keyKeyboardReport {
			continue
		}
		if k == keyFocusIn || k == keyFocusOut {
			if k == keyFocusIn {
				previous = nil
			}
			continue
		}
		// Ctrl+C must retain its generation-wide meaning even when search or
		// the reader command menu currently owns the input focus.
		if k == 3 && interrupt != nil {
			interrupt()
			continue
		}
		if e.LiveTranscript && k == 15 && !menu.open && !editing {
			e.ReadOnlyToolsExpanded = !e.ReadOnlyToolsExpanded
			rows := e.transcriptRows(width)
			if !slices.Equal(rows, v.rows) {
				e.mouseSelecting = false
			}
			v.remapRows(rows)
			previous = nil
			continue
		}
		if k == 20 && e.OnHotkey != nil && !menu.open && !editing {
			if status, handled := e.OnHotkey(byte(k)); handled {
				e.ShowToast(strings.TrimPrefix(strings.TrimSpace(status), "· "), ToastInfo)
				if e.InAltScreen && !fullscreenReading {
					e.PaintBottom()
				}
				previous = nil
				continue
			}
		}
		if readOnlyComposer && !menu.open && !editing {
			if composerFocused {
				switch k {
				case 0x1b:
					composerFocused = false
				case '\r', '\n':
					text := strings.TrimSpace(composer.plainText())
					if strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "//") {
						e.ReaderCommand = text
						composer = draft{}
						return nil
					}
					if text != "" {
						e.ShowToast(e.ReadOnlyComposer, ToastInfo)
					}
				case keyText:
					composer.insertText(text)
				case keyPaste:
					composer.insertPaste(text)
				case keyNewline, keyFollowUp:
					composer.insertText("\n")
				case keyLeft, 2:
					composer.pos = max(0, composer.pos-1)
				case keyRight, 6:
					composer.pos = min(len(composer.cells), composer.pos+1)
				case keyHome, 1:
					composer.lineStart()
				case keyEnd, 5:
					composer.lineEnd()
				case keyWordLeft:
					composer.pos = composer.wordBoundary(-1)
				case keyWordRight:
					composer.pos = composer.wordBoundary(1)
				case 8, 127:
					composer.remove(composer.pos - 1)
				case keyDelete, 4:
					composer.remove(composer.pos)
				case keyUp, keyDown:
					direction := -1
					if k == keyDown {
						direction = 1
					}
					moveDraftVertical(&composer, prompt, w, nil, direction, &preferredColumn)
				case keyWheelUp, keyWheelDown, keyPageUp, keyPageDown, keyCtrlUp, keyCtrlDown:
					composerFocused = false
				case keyMousePress:
					if _, row, ok := mousePosition(text); ok && row >= topRows+bodyRows-composerHeight && row < topRows+bodyRows {
						continue
					}
					composerFocused = false
				default:
					continue
				}
				if composerFocused || k == 0x1b {
					continue
				}
			} else if k == keyText && !v.visual && strings.Contains("iIaAoO", text) && len(text) == 1 {
				switch text {
				case "I":
					composer.lineStart()
				case "a":
					composer.pos = min(len(composer.cells), composer.pos+1)
				case "A":
					composer.lineEnd()
				case "o":
					composer.lineEnd()
					composer.insertText("\n")
				case "O":
					composer.lineStart()
					composer.insertText("\n")
					composer.pos--
				}
				composerFocused = true
				continue
			} else if k == '\r' || k == '\n' {
				composerFocused = true
				continue
			}
		}
		if v.searchEditing {
			switch k {
			case 0x1b, 13, 10:
				v.searchEditing = false
				if v.searchQuery == "" || (e.InAltScreen && !fullscreenReading) {
					if err := restoreReaderChrome(); err != nil {
						return err
					}
				}
			case 8, 127:
				r := []rune(v.searchQuery)
				if len(r) > 0 {
					v.searchQuery = string(r[:len(r)-1])
				}
				v.searchSelect(0, visible)
			case keyText, keyPaste:
				v.searchQuery += text
				v.searchSelect(0, visible)
				if len(transcriptMatches(v.rows, v.searchQuery)) > 0 {
					v.cursorActive = true
				}
			}
			previous = nil
			continue
		}
		if v.command != nil || menu.open {
			var value string
			if v.command != nil {
				var closed bool
				value, closed = v.command.handle(e, k, text)
				if !closed {
					continue
				}
				v.command = nil
				previous = nil
				if err := restoreReaderChrome(); err != nil {
					return err
				}
			} else {
				if k == keyMousePress {
					if index := readerPopup.popupMouseIndex(text); index >= 0 && index < len(readerPopup.suggestions) {
						menu.selected, k = index, '\r'
					}
				}
				value = menu.handle(k, text, readerPopup.suggestions)
			}
			if value != "" {
				if stop == nil {
					if value == "/quit" {
						e.QuitRequested = true
						return io.EOF
					}
					e.ReaderCommand = value
					return nil
				}
				if e.BusyCommand != nil {
					e.BusyCommand(value)
				}
			}
			if !menu.open {
				readerPopup.popupHeight, readerPopup.popupScroll = 0, 0
				readerPopup.popupRows = nil
			}
			continue
		}
		if e.ModalEditing && !v.visual && k == keyText && text == ":" {
			v.countPrefix = 0
			pendingMotion = ""
			v.command = &commandLine{history: len(e.colonHistory)}
			v.command.suggest(e)
			continue
		}
		if k == keyText && text == " " && e.hasLeaderMenu() {
			v.countPrefix = 0
			menu.open = true
			continue
		}
		if command := e.normalTabCommand(k, text, v.visual); command != "" {
			pendingMotion = ""
			if stop == nil {
				e.ReaderCommand = command
				return nil
			}
			if e.BusyCommand != nil {
				e.BusyCommand(command)
			}
			continue
		}
		if k == 0x1b && (v.countPrefix != 0 || pendingMotion != "") {
			v.countPrefix, pendingMotion = 0, ""
			continue
		}
		if handled := v.vimScroll(k, text, visible, &pendingMotion); handled {
			v.cursorActive = true
			v.messageActive = false
			v.followLatest = v.atLatest(visible) && v.row == len(v.rows)-1
			continue
		}
		if k == keyText && (text == "*" || text == "#") && !v.visual {
			if v.searchWordAtCursor(text == "#", visible) {
				v.cursorActive, v.messageActive = true, false
			}
			v.countPrefix = 0
			continue
		}
		if k == keyText && (text == "/" || text == "?") {
			v.countPrefix = 0
			v.searchBackward = text == "?"
			v.searchEditing = true
			v.searchQuery = ""
			v.searchIndex = 0
			v.messageActive = false
			previous = nil
			continue
		}
		if k == keyText && (text == "n" || text == "N") {
			v.cursorActive = true
			step := 1
			if text == "N" {
				step = -1
			}
			if v.countPrefix > 0 {
				step *= v.countPrefix
			}
			v.countPrefix = 0
			if v.searchBackward && v.searchQuery != "" {
				step = -step
			}
			if v.searchQuery != "" {
				v.searchSelect(step, visible)
			} else {
				v.messageSpans = transcriptMessageSpans(v.rows)
				v.selectMessage(step, visible)
			}
			previous = nil
			continue
		}
		if k == keyText && text == "y" && v.searchQuery == "" && !v.visual && !e.mouseSelecting {
			if v.messageActive {
				e.copySelection(v.selectedMessageText())
			}
			previous = nil
			continue
		}
		if k == 0x1b && v.searchQuery != "" {
			v.searchQuery = ""
			v.searchEditing = false
			if err := restoreReaderChrome(); err != nil {
				return err
			}
			previous = nil
			continue
		}
		if e.scrollContextPopup(k, text) {
			continue
		}
		if e.contextPopupHeight > 0 && k != keyMousePress && k != keyMouseRelease && k != keyMouseDrag {
			e.closeContextPopup()
			if err := restoreReaderChrome(); err != nil {
				return err
			}
			previous = nil
			if k == 0x1b {
				continue
			}
		}
		if k == 0x1b {
			e.wheelScrollInterrupted(k)
		}
		if k != keyWheelUp && k != keyWheelDown && k != 0x1b {
			e.wheelSuppressedUntil = time.Time{}
		}
		if k == 3 {
			if e.ModalEditing && resizeComposer != nil {
				return ErrInterruptedEmpty
			}
			continue
		}
		if k == 4 && e.ModalEditing && resizeComposer != nil && stop == nil {
			return io.EOF
		}
		page := max(1, visible-1)
		if k == keyMousePress || k == keyMouseDrag || k == keyMouseRelease {
			col, row, ok := mousePosition(text)
			if !ok {
				continue
			}
			if k == keyMousePress {
				hitHandled := false
				for _, hit := range cornerHits {
					if row == topRows+hit.row && col >= hit.startCol && col < hit.endCol {
						switch hit.action {
						case "follow":
							v.row = max(0, len(v.rows)-1)
							v.top = max(0, len(v.rows)-visible)
							v.followLatest = true
							v.newRowsBelow = 0
							v.viewportDetached = false
						case "dismiss":
							e.ClearToast()
						}
						previous = nil
						hitHandled = true
						break
					}
				}
				if hitHandled {
					continue
				}
			}
			if readOnlyComposer && k == keyMousePress && row >= topRows+bodyRows-composerHeight && row < topRows+bodyRows {
				composerFocused = true
				continue
			}
			if scrollbarDragging || (k == keyMousePress && scrollbarActive && col == w-1 && row >= topRows && row < topRows+visible) {
				if k == keyMousePress {
					start, size := scrollbarThumb(v.top, visible, len(v.rows))
					pointer := row - topRows
					scrollbarGrab = size / 2
					if pointer >= start && pointer < start+size {
						scrollbarGrab = pointer - start
					}
					scrollbarDragging = true
					e.mouseSelecting = false
				}
				v.top = scrollbarTop(row-topRows, scrollbarGrab, visible, len(v.rows))
				v.followLatest = v.atLatest(visible)
				v.viewportDetached = true
				if v.followLatest {
					v.newRowsBelow = 0
				}
				if k == keyMouseRelease {
					scrollbarDragging = false
				}
				continue
			}
			if e.ModalEditing && k == keyMousePress && !fullscreenReading && e.InAltScreen && row >= topRows+bodyRows && row < height-e.anchor.lines {
				if readOnlyComposer {
					composerFocused = true
					continue
				}
				return nil
			}
			if !fullscreenReading && k == keyMousePress {
				wasOpen := e.contextPopupHeight > 0
				e.contextReader = true
				handled := e.handleContextClick(row, col)
				if wasOpen && e.contextPopupHeight == 0 {
					if err := restoreReaderChrome(); err != nil {
						return err
					}
					previous = nil
				}
				if handled {
					e.mouseSelecting = false
					continue
				}
			}
			footerRows := len(footer)
			if e.InAltScreen {
				footerRows = e.anchor.lines
			}
			if !fullscreenReading && k == keyMousePress && e.OnQueueClick != nil && e.OnQueueClick(row, col, w, height, footerRows) {
				previous = nil
				continue
			}
			if k == keyMousePress {
				v.selectionActive = false
				e.mouseSelecting = row >= topRows && row < topRows+visible && v.top+row-topRows < len(v.rows)
				if e.mouseSelecting {
					v.cursorActive = true
					v.messageActive = false
					v.row = v.top + row - topRows
					v.preferred = searchTextColumn(matches, v.row, max(0, col-gutterWidth), contentWidth)
					v.move(keyIgnore, "", 1)
					v.viewportDetached = false
					v.followLatest = v.row == len(v.rows)-1 && v.top+visible >= len(v.rows)
					if v.followLatest {
						v.newRowsBelow = 0
					}
					e.mouseStartRow, e.mouseStartCol = v.row, v.column
					v.mouseRow, v.mouseColumn = v.row, v.column
				}
			} else if e.mouseSelecting {
				row = max(0, min(row-topRows, visible-1)) + v.top
				col = searchTextColumn(matches, row, max(0, col-gutterWidth), contentWidth)
				v.mouseRow, v.mouseColumn = min(row, len(v.rows)-1), col
				if k == keyMouseRelease {
					e.mouseSelecting = false
					v.row, v.column, v.preferred = v.mouseRow, col, col
					if row != e.mouseStartRow || col != e.mouseStartCol {
						e.copySelection(selectedText(v.rows, e.mouseStartRow, e.mouseStartCol, v.mouseRow, col))
						v.selectionActive = true
					} else if !focusedReading && e.OnDocumentClick != nil && e.OnDocumentClick(row, width) {
						v.rows = e.transcriptRows(width)
						v.row = min(row, len(v.rows)-1)
						v.followLatest = false
						v.move(keyIgnore, "", 1)
					}
				}
			}
			continue
		}
		if k == keyWheelUp || k == keyWheelDown {
			if e.wheelScrollInterrupted(k) {
				continue
			}
			v.cursorActive = true
			lines := -3
			if k == keyWheelDown {
				lines = 3
			}
			// Following the latest rows can remove the live-output hint and
			// change the viewport height. Don't skip those intermediate frames.
			exitAtLatest := !fullscreenReading && !e.ModalEditing
			if v.newRowsBelow == 0 {
				limit := v.wheelRunLimit(k, visible, exitAtLatest)
				lines *= 1 + e.input.consumeBufferedWheelRun(k, text, limit)
			}
			v.scrollViewport(lines, visible)
			v.followLatest = false
			if k == keyWheelDown && v.atLatest(visible) {
				v.followLatest = true
				if exitAtLatest {
					return nil
				}
			}
			continue
		}
		if k == keyText && v.policy.Bindings[text] == "export" && e.TranscriptExport != nil {
			path, exportErr := e.TranscriptExport()
			if exportErr != nil {
				return exportErr
			}
			e.ShowToast("Exported session to "+cleanText(path), ToastInfo)
			previous = nil
			continue
		}
		if k == keyText && (text == "v" || text == "V") {
			v.cursorActive = true
			if v.viewportDetached && !v.visual {
				v.row = min(max(v.row, v.top), min(len(v.rows)-1, v.top+visible-1))
				v.viewportDetached = false
			}
			if v.visual && (text == "v" && !v.visualLine || text == "V" && v.visualLine) {
				v.visual = false
				v.visualLine = false
				continue
			}
			v.visual = true
			if v.selectionActive {
				v.visualStart, v.visualColumn = e.mouseStartRow, e.mouseStartCol
				v.row, v.column = v.mouseRow, v.mouseColumn
			} else {
				v.visualStart, v.visualColumn = v.row, v.column
			}
			v.selectionActive = false
			v.visualLine = text == "V"
			continue
		}
		if k == keyText && text == "y" && v.visual {
			start, startColumn, end, endColumn := v.visualBounds()
			selected := selectedText(v.rows, start, startColumn, end, endColumn)
			if v.visualLine {
				start, end := min(v.visualStart, v.row), max(v.visualStart, v.row)
				var lines strings.Builder
				for i := start; i <= end && i < len(v.rows); i++ {
					lines.WriteString(ansi.Strip(v.rows[i]))
					lines.WriteByte('\n')
				}
				selected = lines.String()
			}
			e.copySelection(selected)
			previous = nil
			continue redraw
		}
		if e.ModalEditing && k == 0x1b {
			v.cursorActive = false
			v.messageActive = false
			v.visual, v.visualLine = false, false
			v.selectionActive = false
			e.mouseSelecting = false
			previous = nil
			continue
		}
		k = readerKey(k)
		if v.selectionActive && isTranscriptNavigation(k, text, v.policy) {
			v.visual = true
			v.visualLine = false
			v.visualStart, v.visualColumn = e.mouseStartRow, e.mouseStartCol
			v.row, v.column, v.preferred = v.mouseRow, v.mouseColumn, v.mouseColumn
			v.selectionActive = false
		}
		// Keyboard navigation resumes from the visible portion of the document.
		if v.viewportDetached && (k == keyUp || k == keyDown || k == keyPageUp || k == keyPageDown || k == keyLeft || k == keyRight || k == keyHome || k == keyEnd || k == keyText && (v.policy.Bindings[text] == "up" || v.policy.Bindings[text] == "down" || v.policy.Bindings[text] == "page-up" || v.policy.Bindings[text] == "page-down" || v.policy.Bindings[text] == "top" || v.policy.Bindings[text] == "bottom" || v.policy.Bindings[text] == "left" || v.policy.Bindings[text] == "right" || v.policy.Bindings[text] == "home" || v.policy.Bindings[text] == "end")) {
			v.row = min(max(v.row, v.top), min(len(v.rows)-1, v.top+visible-1))
			v.viewportDetached = false
		}
		if isTranscriptNavigation(k, text, v.policy) && v.searchQuery == "" {
			v.messageActive = false
		}
		if !v.move(k, text, page) {
			v.countPrefix = 0
			// Persist the same viewport that would have been painted after this
			// key. In particular, Esc/a can arrive immediately after j/k, before
			// the next draw iteration has clamped the viewport around the cursor.
			clampTranscriptViewport(&v, visible)
			v.top = max(0, v.top)
			return nil
		}
		if isTranscriptNavigation(k, text, v.policy) {
			v.cursorActive = true
			clampTranscriptViewport(&v, visible)
			v.followLatest = v.atLatest(visible) && v.row == len(v.rows)-1
			if v.followLatest {
				v.newRowsBelow = 0
			}
		}
	}
}

type transcriptSpan struct {
	start, end int
	kind       string
}

func transcriptMessageSpans(rows []string) []transcriptSpan {
	var spans []transcriptSpan
	start := -1
	kind := ""
	flush := func(end int) {
		if start < 0 {
			return
		}
		for end > start && strings.TrimSpace(ansi.Strip(rows[end-1])) == "" {
			end--
		}
		if start >= 0 && end > start {
			spans = append(spans, transcriptSpan{start: start, end: end, kind: kind})
		}
	}
	for i, raw := range rows {
		plain := strings.TrimSpace(ansi.Strip(raw))
		rowKind := ""
		switch {
		case strings.HasPrefix(plain, PromptPrefix):
			rowKind = "user"
		case strings.HasPrefix(plain, "✦ "):
			rowKind = "assistant"
		}
		if rowKind != "" {
			flush(i)
			start, kind = i, rowKind
			continue
		}
		// A prompt ends at the blank separator before status/tool/reply rows.
		// Indented blank-line continuations stay inside a multi-paragraph prompt.
		if kind == "user" && plain == "" {
			next := ""
			for j := i + 1; j < len(rows); j++ {
				if s := strings.TrimSpace(ansi.Strip(rows[j])); s != "" {
					next = s
					break
				}
			}
			if !strings.HasPrefix(next, ChatIndent) {
				flush(i)
				start, kind = -1, ""
			}
		}
	}
	flush(len(rows))
	return spans
}

func (v *transcriptView) selectMessage(step, visible int) bool {
	if len(v.messageSpans) == 0 {
		v.messageSpans = transcriptMessageSpans(v.rows)
	}
	if len(v.messageSpans) == 0 {
		return false
	}
	base := -1
	for i, span := range v.messageSpans {
		if span.start <= v.row {
			base = i
		}
	}
	target := base + step
	if target < 0 || target >= len(v.messageSpans) {
		return false
	}
	v.messageIndex = target
	v.messageActive = true
	span := v.messageSpans[v.messageIndex]
	v.row, v.column = span.start, 0
	v.preferred = 0
	v.viewportDetached, v.followLatest = false, false
	if v.row < v.top {
		v.top = v.row
	}
	if v.row >= v.top+visible {
		v.top = max(0, v.row-visible+1)
	}
	return true
}

func (v *transcriptView) selectedMessageText() string {
	if !v.messageActive || v.messageIndex < 0 || v.messageIndex >= len(v.messageSpans) {
		return ""
	}
	span := v.messageSpans[v.messageIndex]
	var b strings.Builder
	for i := span.start; i < span.end && i < len(v.rows); i++ {
		b.WriteString(ansi.Strip(v.rows[i]))
		b.WriteByte('\n')
	}
	return b.String()
}

type transcriptMatch struct {
	row, col, end      int
	startByte, endByte int
}

func transcriptMatches(rows []string, query string) []transcriptMatch {
	if query == "" {
		return nil
	}
	var matches []transcriptMatch
	for row, raw := range rows {
		plain := ansi.Strip(raw)
		for offset := 0; offset < len(plain); {
			i := strings.Index(plain[offset:], query)
			if i < 0 {
				break
			}
			i += offset
			matches = append(matches, transcriptMatch{
				row:       row,
				col:       ansi.StringWidth(plain[:i]),
				end:       ansi.StringWidth(plain[:i+len(query)]),
				startByte: i,
				endByte:   i + len(query),
			})
			offset = i + len(query)
		}
	}
	return matches
}

// Paint the document caret as a stationary cell rather than the terminal cursor.
func documentCursorCell(row string, column, width int) string {
	if column < 0 || column >= width {
		return row
	}
	cells := uniseg.NewGraphemes(ansi.Strip(row))
	start := 0
	for cells.Next() {
		end := start + cells.Width()
		if column < end {
			cursor := "\x1b[" + theme.Current().CursorFG + ";" + theme.Current().CursorBG + "m"
			return ansi.Cut(row, 0, start) + cursor + cells.Str() + "\x1b[0m" + ansi.Cut(row, end, width)
		}
		start = end
	}
	cursor := "\x1b[" + theme.Current().CursorFG + ";" + theme.Current().CursorBG + "m"
	return row + strings.Repeat(" ", max(0, column-start)) + cursor + " \x1b[0m"
}

func searchRowMatches(matches []transcriptMatch, row int) ([]transcriptMatch, int) {
	first := sort.Search(len(matches), func(i int) bool { return matches[i].row >= row })
	end := first
	for end < len(matches) && matches[end].row == row {
		end++
	}
	return matches[first:end], first
}

func searchBadge(index, total int) string {
	return fmt.Sprintf(" [%d/%d]", index+1, total)
}

func searchScreenColumn(matches []transcriptMatch, row, column, width int) int {
	hits, first := searchRowMatches(matches, row)
	screen := column
	for i, hit := range hits {
		badge := len(searchBadge(first+i, len(matches)))
		if hit.end > column || hit.end+screen-column+badge > width {
			break
		}
		screen += badge
	}
	return screen
}

func searchTextColumn(matches []transcriptMatch, row, column, width int) int {
	hits, first := searchRowMatches(matches, row)
	inserted := 0
	for i, hit := range hits {
		badge := len(searchBadge(first+i, len(matches)))
		if column < hit.end || hit.end+inserted+badge > width {
			break
		}
		column = max(hit.end, column-badge)
		inserted += badge
	}
	return column
}

// Search annotations belong to the rendered row, leaving the transcript and
// selection coordinates untouched. Replay the row's SGR state after each hit.
func highlightSearch(row string, matches []transcriptMatch, first, total, width int, color bool) string {
	var out, active strings.Builder
	style := "\x1b[0;" + theme.Current().SearchHighlight + "m"
	index, plainPos, start, inserted := 0, 0, 0, 0
	writeText := func(segment string) {
		end := plainPos + len(segment)
		cursor := plainPos
		for index < len(matches) && matches[index].startByte < end {
			hit := matches[index]
			from, to := max(cursor, hit.startByte), min(end, hit.endByte)
			out.WriteString(segment[cursor-plainPos : from-plainPos])
			if color {
				out.WriteString(style)
			}
			out.WriteString(segment[from-plainPos : to-plainPos])
			if to == hit.endByte {
				badge := searchBadge(first+index, total)
				if hit.end+inserted+len(badge) <= width {
					if color {
						out.WriteString("\x1b[0m ")
						out.WriteString(style)
						out.WriteString(badge[1:])
					} else {
						out.WriteString(badge)
					}
					inserted += len(badge)
				}
				index++
			}
			if color {
				out.WriteString("\x1b[0m")
				out.WriteString(active.String())
			}
			cursor = to
			if to == end {
				break
			}
		}
		out.WriteString(segment[cursor-plainPos:])
		plainPos = end
	}
	for _, loc := range transcriptStyle.FindAllStringIndex(row, -1) {
		writeText(row[start:loc[0]])
		sgr := row[loc[0]:loc[1]]
		out.WriteString(sgr)
		if sgr == "\x1b[0m" || sgr == "\x1b[m" {
			active.Reset()
		} else {
			active.WriteString(sgr)
		}
		start = loc[1]
	}
	writeText(row[start:])
	rendered := ansi.Truncate(out.String(), width, "")
	if color {
		rendered += "\x1b[0m"
	}
	return rendered
}

func (v *transcriptView) searchSelect(step, visible int) {
	matches := transcriptMatches(v.rows, v.searchQuery)
	if len(matches) == 0 {
		v.searchIndex = 0
		return
	}
	if step == 0 {
		if v.searchBackward {
			v.searchIndex = len(matches) - 1
			for i := len(matches) - 1; i >= 0; i-- {
				if matches[i].row <= v.row {
					v.searchIndex = i
					break
				}
			}
		} else {
			v.searchIndex = 0
			for i, m := range matches {
				if m.row >= v.row {
					v.searchIndex = i
					break
				}
			}
		}
	} else {
		v.searchIndex = (v.searchIndex + step) % len(matches)
		if v.searchIndex < 0 {
			v.searchIndex += len(matches)
		}
	}
	match := matches[v.searchIndex]
	v.row, v.column, v.preferred = match.row, match.col, match.col
	v.viewportDetached, v.followLatest = false, false
	if v.row < v.top {
		v.top = v.row
	}
	if v.row >= v.top+visible {
		v.top = v.row - visible + 1
	}
}

func widthForTranscript(fd int) int {
	width, _ := terminalSize(fd)
	if width >= 8 {
		width--
	}
	return width
}

// visualBounds uses the same inclusive cell range for rendering and copying.
func (v *transcriptView) visualBounds() (int, int, int, int) {
	if v.visualLine {
		start, end := min(v.visualStart, v.row), max(v.visualStart, v.row)
		return start, 0, end, max(0, ansi.StringWidth(v.rows[end])-1)
	}
	return v.visualStart, v.visualColumn, v.row, v.column
}

// Preserve matching document rows when switching between projections. A tool
// row with no counterpart falls back to the nearest surrounding visible row.
func (v *transcriptView) remapRows(next []string) {
	old := v.rows
	if slices.Equal(old, next) {
		return
	}
	// Projection rows have no stable identity for selection endpoints. Clear
	// every selection rather than letting old coordinates copy unrelated text.
	v.visual, v.visualLine, v.selectionActive, v.messageActive = false, false, false, false
	v.visualStart, v.visualColumn, v.mouseRow, v.mouseColumn = 0, 0, 0, 0
	v.messageSpans = transcriptMessageSpans(next)
	v.messageIndex = 0
	mapRow := func(row int) int {
		if len(old) == 0 || len(next) == 0 {
			return 0
		}
		row = max(0, min(row, len(old)-1))
		for distance := 0; distance < len(old); distance++ {
			for _, i := range []int{row - distance, row + distance} {
				if i < 0 || i >= len(old) || strings.TrimSpace(ansi.Strip(old[i])) == "" {
					continue
				}
				best, delta := -1, int(^uint(0)>>1)
				for j, line := range next {
					if line == old[i] && absInt(j-i) < delta {
						best, delta = j, absInt(j-i)
					}
				}
				if best >= 0 {
					return max(0, min(len(next)-1, best+row-i))
				}
			}
		}
		return min(row, len(next)-1)
	}
	v.row, v.top = mapRow(v.row), mapRow(v.top)
	v.rows = next
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func clampTranscriptViewport(v *transcriptView, visible int) {
	v.top = max(0, min(v.top, len(v.rows)-visible))
	if !v.viewportDetached {
		v.top = max(v.row-visible+1, min(v.top, v.row))
	}
}

func (e *Editor) transcriptRows(width int) []string {
	transcript := e.Transcript(width)
	if e.TranscriptAppend != nil {
		appendix := strings.Trim(e.TranscriptAppend(width), "\n")
		if appendix != "" {
			transcript = strings.TrimRight(transcript, "\n") + "\n" + appendix
		}
	}
	return transcriptRows(transcript, width)
}

func isTranscriptNavigation(k key, text string, policy BrowserPolicy) bool {
	if k == keyUp || k == keyDown || k == keyPageUp || k == keyPageDown || k == keyLeft || k == keyRight || k == keyHome || k == keyEnd {
		return true
	}
	switch policy.Bindings[text] {
	case "up", "down", "page-up", "page-down", "top", "bottom", "left", "right", "home", "end":
		return k == keyText
	}
	return false
}

// transcriptHighlightSeq is the reader's focus-row background sequence.
func transcriptHighlightSeq() string { return "\x1b[" + theme.Current().FocusBG + "m" }

func highlightTranscriptRow(row string, width int) string {
	highlight := transcriptHighlightSeq()
	// Reapply the row background after every SGR, including 49 and embedded
	// background colors, while leaving foreground and other attributes intact.
	row = transcriptStyle.ReplaceAllStringFunc(row, func(s string) string { return s + highlight })
	padding := max(0, width-ansi.StringWidth(row))
	return highlight + row + strings.Repeat(" ", padding) + "\x1b[0m"
}

var transcriptStyle = regexp.MustCompile("\x1b\\[[0-9;]*m")

// Keep SGR colors across wraps and make every row safe to draw independently.
func transcriptRows(text string, width int) []string {
	var safe strings.Builder
	start := 0
	for _, loc := range transcriptStyle.FindAllStringIndex(text, -1) {
		safe.WriteString(cleanText(text[start:loc[0]]))
		safe.WriteString(text[loc[0]:loc[1]])
		start = loc[1]
	}
	safe.WriteString(cleanText(text[start:]))
	cleaned := strings.ReplaceAll(strings.TrimRight(safe.String(), "\n"), "\t", "    ")
	var rows []string
	var active strings.Builder
	for _, line := range strings.Split(cleaned, "\n") {
		styledLine := active.String() + line
		for _, style := range transcriptStyle.FindAllString(line, -1) {
			if style == "\x1b[0m" || style == "\x1b[m" {
				active.Reset()
			} else {
				active.WriteString(style)
			}
		}
		if active.Len() > 0 {
			styledLine += "\x1b[0m"
		}
		plain := ansi.Strip(styledLine)
		if width >= 5 && (strings.HasPrefix(plain, PromptPrefix) || strings.HasPrefix(plain, ChatIndent) || strings.HasPrefix(plain, "✦ ") || strings.HasPrefix(plain, " ")) {
			prefix := ansi.Cut(styledLine, 0, 2)
			body := ansi.Cut(styledLine, 2, ansi.StringWidth(styledLine))
			parts := wrapStyledRows(body, width-2)
			for i := range parts {
				if i == 0 {
					rows = append(rows, prefix+parts[i])
				} else {
					rows = append(rows, ChatIndent+parts[i])
				}
			}
			continue
		}
		rows = append(rows, wrapStyledRows(styledLine, width)...)
	}
	return rows
}

func wrapStyledRows(text string, width int) []string {
	wrapped := AvoidLineStartPunctuation(text, width)
	rows := strings.Split(wrapped, "\n")
	var active strings.Builder
	for i, row := range rows {
		rows[i] = active.String() + row
		for _, style := range transcriptStyle.FindAllString(row, -1) {
			if style == "\x1b[0m" || style == "\x1b[m" {
				active.Reset()
			} else {
				active.WriteString(style)
			}
		}
		if active.Len() > 0 {
			rows[i] += "\x1b[0m"
		}
	}
	return rows
}

// TranscriptRows returns the terminal-wrapped rows a transcript occupies.
func TranscriptRows(text string, width int) []string { return transcriptRows(text, width) }
