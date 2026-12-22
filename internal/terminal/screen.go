package terminal

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
	"github.com/rivo/uniseg"
	"golang.org/x/term"
)

// PromptPrefix and ChatIndent share the same terminal width so prompts, status
// and replies use a common text column without a left gutter.
const (
	PromptPrefix = "› "
	ChatIndent   = "  "
	prompt       = PromptPrefix
)

type screen struct {
	out                                           io.Writer
	fd                                            int
	rows                                          int
	row, col                                      int
	bottom                                        func(int) []string
	top                                           func(int) []string
	anchor                                        *bottomAnchor
	color                                         bool
	placeholder                                   string
	relativeLineNumbers                           bool
	busySuffix                                    string
	promptOnSubmit                                bool
	transcriptOutput                              bool
	composerFocus, alwaysControl                  bool
	passiveCursor, steadyCursor                   bool
	suggestions                                   []Completion
	selected                                      int
	menuRows                                      int
	popupTop, popupLeft, popupWidth, popupHeight  int
	popupScroll, popupContentHeight               int
	popupRows                                     []string
	popupDetail                                   string
	popupPinFirst                                 bool
	popupLarge                                    bool
	popupCurrent                                  string
	popupLargeDrawn                               bool
	popupRight                                    bool
	popupHeaders                                  []string
	popupSessionColumns                           bool
	pickerKeys                                    bool
	popupChoices                                  []Choice
	popupTitle, popupControls, popupSearchHint    string
	popupListOffset                               int
	popupTabs                                     [2]string
	popupFavoriteTab                              bool
	popupQuery                                    string
	composerRows                                  []string
	selectionStart, selectionEnd                  int
	expanded, manualScroll                        bool
	draftTop, draftTotal, draftHeight, draftWidth int
	frameInvalidation                             uint64
	lastWidth, lastHeight                         int
	restore                                       func()
	restoreRegion                                 func(top, left, width, height int)
	paintOverlay                                  func(top, left int, rows []string)
	paintBody                                     func()
	// header and composer reserve rows outside the scrolling body: the header
	// sits on top and the composer above the footer. Zero keeps inline mode.
	header   int
	composer int
}

// bottomAnchor remembers the scroll region so the footer stays under the transcript.
type bottomAnchor struct {
	width, height, lines, topLines int
	composer                       int
	active                         bool
}

func terminalSize(fd int) (width, height int) {
	width, height, err := term.GetSize(fd)
	if err != nil || width < 1 || height < 1 {
		return 80, 24
	}
	return width, height
}

// BodyBottomRow reports the last scrolling-body row for the active region.
func (s *screen) BodyBottomRow() int {
	if s.anchor == nil || !s.anchor.active {
		return 0
	}
	return s.anchor.height - s.anchor.lines - s.anchor.composer
}

// composerControl reserves room for a text button without covering draft cells.
func (s *screen) composerControl(width int) string {
	return ""
}

// toggleComposer shares hit testing between the idle and busy editors.
func (s *screen) toggleComposer(k key, text string) bool {
	return false
}

func (s *screen) reserveSize() {
	width, height := terminalSize(s.fd)
	s.reserve(width, height)
}

func (s *screen) redraw(lead string, cells []cell, cursor int, label func(cell) string) error {
	if s.frameInvalidation != 0 {
		s.composerRows = nil
		s.popupRows = nil
		s.popupHeight = 0
		s.frameInvalidation = 0
	}
	pal := theme.Current()
	composerBG := pal.ComposerBG
	if s.composerFocus {
		composerBG = pal.ComposerFocusBG
	}
	width, height := terminalSize(s.fd)
	resized := s.lastWidth != 0 && (s.lastWidth != width || s.lastHeight != height)
	if resized {
		s.composerRows = nil
		s.popupRows = nil
		s.popupHeight = 0
	}
	s.lastWidth, s.lastHeight = width, height
	fullscreen := s.composer > 0
	// Keep the busy picker overlay between spinner ticks and search keystrokes.
	if s.popupHeight > 0 && !s.popupLarge {
		if err := s.clearPopup(); err != nil {
			return err
		}
	}
	control := s.composerControl(width)
	textWidth := width
	if control != "" {
		textWidth -= len(control) + 1
	}
	draftRows, _, _ := layout(lead, cells, cursor, textWidth, label)
	if fullscreen {
		menuHeight := min(5, len(s.suggestions))
		available := max(1, height-s.header-s.anchorFooterRows()-1)
		if s.expanded {
			s.composer = available
		} else {
			s.composer = min(available, max(1, min(6, len(draftRows)))+menuHeight)
		}
	}
	if s.anchor != nil && !s.anchor.active && s.fd < 0 {
		height = 30
		width = 100
	}
	oldComposer := 0
	if s.anchor != nil {
		oldComposer = s.anchor.composer
	}
	height = s.reserve(width, height)
	if fullscreen && s.anchor != nil && (resized || oldComposer != s.anchor.composer) {
		// Cached rows are indexed relative to composerTop, which moves when
		// the draft grows or shrinks. Identical text at a different absolute
		// row must still be repainted.
		s.composerRows = nil
		if s.paintBody != nil {
			s.paintBody()
		}
	}
	menuCount := 0
	if fullscreen {
		menuCount = min(5, len(s.suggestions), max(0, s.composer-1))
	}
	editorHeight := max(1, height-menuCount)
	layoutWidth := textWidth
	if fullscreen && textWidth > 3 && len(draftRows) > editorHeight {
		layoutWidth--
	}
	s.draftWidth = layoutWidth
	rows, row, col := layout(lead, cells, cursor, layoutWidth, label)
	if s.selectionEnd > s.selectionStart && s.selectionEnd <= len(cells) {
		_, startRow, startCol := layout(lead, cells, s.selectionStart, layoutWidth, label)
		_, endRow, endCol := layout(lead, cells, s.selectionEnd, layoutWidth, label)
		for i := startRow; i <= endRow && i < len(rows); i++ {
			from, to := 0, ansi.StringWidth(rows[i])
			if i == startRow {
				from = startCol
			}
			if i == endRow {
				to = endCol
			}
			if to > from {
				rows[i] = highlightSelection(rows[i], i, i, from, i, to-1)
			}
		}
	}
	// Wheel scrolling keeps its viewport until the next editing action.
	if !s.manualScroll {
		s.draftTop = max(0, row-editorHeight+1)
	}
	s.draftTotal, s.draftHeight = len(rows), editorHeight
	s.draftTop = min(max(0, s.draftTop), max(0, len(rows)-editorHeight))
	start := s.draftTop
	rows, row = rows[start:min(start+editorHeight, len(rows))], row-start
	row = min(max(0, row), editorHeight-1)
	if fullscreen && layoutWidth < textWidth {
		thumb, size := scrollbarThumb(start, editorHeight, s.draftTotal)
		for i := range rows {
			marker := "│"
			if i >= thumb && i < thumb+size {
				marker = "█"
			}
			rows[i] += strings.Repeat(" ", max(0, textWidth-1-ansi.StringWidth(rows[i]))) + marker
		}
	}
	if start > 0 && lead == prompt && len(rows) > 0 && strings.HasPrefix(rows[0], ChatIndent) {
		rows[0] = lead + strings.TrimPrefix(rows[0], ChatIndent)
	}
	var menu []string
	menuStart := 0
	menuEnd := min(len(s.suggestions), 5)
	if fullscreen {
		menuEnd = min(menuEnd, menuCount)
	}
	menuStart = max(0, min(s.selected-menuEnd+1, len(s.suggestions)-menuEnd))
	menuEnd += menuStart
	for i := menuStart; i < menuEnd; i++ {
		prefix := "  "
		if i == s.selected {
			prefix = "→ "
		}
		line := truncatePlain(prefix+singleLine(s.suggestions[i].Label), max(1, width-1))
		if s.color && i == s.selected {
			line = "\x1b[" + pal.Info + "m" + line + "\x1b[39m"
		}
		menu = append(menu, line)
	}
	rows = append(rows, menu...)
	var b strings.Builder
	if s.composer > 0 && s.anchor != nil && s.anchor.active {
		s.rows, s.row = 0, 0
	} else {
		b.WriteByte('\r')
		moveUp(&b, min(s.row, height-1))
	}
	newComposerRows := make([]string, s.composer)
	composerTop := 0
	if fullscreen && s.anchor != nil && s.anchor.active {
		composerTop = s.anchor.height - s.anchor.lines - s.anchor.composer + 1
	}
	if fullscreen && composerTop > 0 {
		if s.busySuffix != "" && len(rows) > 0 {
			i := len(rows) - 1
			if budget := textWidth - 1 - ansi.StringWidth(rows[i]); budget > 0 {
				suffix := truncatePlain(s.busySuffix, budget)
				if s.color {
					suffix = "\x1b[" + pal.Muted + "m" + suffix + "\x1b[39m"
				}
				rows[i] += suffix
			}
		}
		for i := 0; i < s.composer; i++ {
			line := ""
			if i < len(rows) {
				line = rows[i]
			}
			if !s.composerFocus && i == 0 && start == 0 && len(cells) == 0 && lead == prompt && s.placeholder != "" && width > 4 {
				ph := truncatePlain(s.placeholder, textWidth-3)
				if s.color {
					line += "\x1b[" + theme.Current().Muted + "m" + ph + "\x1b[39m"
				} else {
					line += ph
				}
			}
			if i == 0 && control != "" {
				line += strings.Repeat(" ", max(0, width-len(control)-ansi.StringWidth(line))) + control
			}
			newComposerRows[i] = line
			if i < len(s.composerRows) && s.composerRows[i] == line {
				continue
			}
			fmt.Fprintf(&b, "\x1b[%d;1H\x1b[2K", composerTop+i)
			if s.color && composerBG != "" {
				fmt.Fprintf(&b, "\x1b[%sm%s\x1b[%d;1H", composerBG, strings.Repeat(" ", max(0, width)), composerTop+i)
			}
			rendered := line
			if i == 0 && s.color && (lead == prompt || s.busySuffix != "") && strings.HasPrefix(rendered, lead) {
				rendered = "\x1b[" + pal.Prompt + "m" + lead + "\x1b[39m" + rendered[len(lead):]
			}
			b.WriteString(rendered)
			if s.color && composerBG != "" {
				b.WriteString("\x1b[0m")
			}
		}
		fmt.Fprintf(&b, "\x1b[%d;1H", composerTop+row)
		if col > 0 {
			fmt.Fprintf(&b, "\x1b[%dC", col)
		}
	} else {
		for i := range max(len(rows), min(s.rows, height)) {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString("\x1b[2K")
			if i < len(rows) {
				line := rows[i]
				if s.color && composerBG != "" {
					fmt.Fprintf(&b, "\x1b[%sm\x1b[2K", composerBG)
				}
				if i == 0 && s.color && lead == prompt && strings.HasPrefix(line, prompt) {
					line = "\x1b[" + pal.Prompt + "m" + prompt + "\x1b[39m" + line[len(prompt):]
				}
				b.WriteString(line)
				if !s.composerFocus && i == 0 && start == 0 && len(cells) == 0 && lead == prompt && s.placeholder != "" && width > 4 {
					ph := truncatePlain(s.placeholder, width-3)
					if s.color {
						b.WriteString("\x1b[" + theme.Current().Muted + "m" + ph + "\x1b[39m")
					} else {
						b.WriteString(ph)
					}
				}
			}
			if s.color && composerBG != "" {
				b.WriteString("\x1b[0m")
			}
		}
		moveUp(&b, max(len(rows), min(s.rows, height))-1-row)
		b.WriteByte('\r')
		if col > 0 {
			fmt.Fprintf(&b, "\x1b[%dC", col)
		}
	}
	var output string
	if s.passiveCursor {
		output = "\x1b[?25l\x1b7" + b.String() + "\x1b8"
	} else if s.steadyCursor {
		output = b.String() + "\x1b[6 q\x1b[?25h"
	} else {
		output = b.String()
	}
	_, err := io.WriteString(s.out, output)
	s.composerRows = newComposerRows
	s.rows, s.row, s.col, s.menuRows = len(rows), row, col, len(menu)

	return err
}

func (s *screen) clearPopup() error {
	if s.popupHeight == 0 {
		return nil
	}
	var err error
	if s.restoreRegion != nil {
		s.restoreRegion(s.popupTop, s.popupLeft, s.popupWidth, s.popupHeight)
	} else {
		var b strings.Builder
		b.WriteString("\x1b7")
		bg := ""
		if s.color {
			bg = themeBackgroundFor(s.composer > 0)
		}
		for row := s.popupTop; row < s.popupTop+s.popupHeight; row++ {
			fmt.Fprintf(&b, "\x1b[%d;%dH%s%s\x1b[0m", row, s.popupLeft, bg, strings.Repeat(" ", s.popupWidth))
		}
		b.WriteString("\x1b8")
		_, err = io.WriteString(s.out, b.String())
	}
	s.popupTop, s.popupLeft, s.popupWidth, s.popupHeight, s.popupScroll = 0, 0, 0, 0, 0
	s.popupRows = nil
	if s.restoreRegion == nil && s.restore != nil {
		s.restore()
	}
	return err
}

func (s *screen) drawPopup(_ []string, width, height int) error {
	if len(s.suggestions) == 0 {
		return s.clearPopup()
	}
	s.popupLargeDrawn = false
	if s.popupLarge && width >= 20 && height >= 10 {
		return s.drawLargePopup(width, height)
	}
	maxWidth := min(72, width-2)
	if maxWidth < 16 {
		return s.clearPopup()
	}
	contentWidth := 0
	for _, item := range s.suggestions {
		contentWidth = max(contentWidth, visibleWidth(singleLine(item.Label)))
	}
	popupWidth := min(maxWidth, max(32, contentWidth+6))
	available := height - s.anchorFooterRows() - s.composer - 3
	if s.anchor != nil && s.anchor.active {
		available = s.anchor.height - s.anchor.lines - s.anchor.composer - 3
	}
	contentHeight := min(len(s.suggestions), min(10, max(1, available)))
	if s.popupRight {
		contentHeight = min(len(s.suggestions), max(1, available))
	}
	if s.popupDetail != "" {
		contentHeight = max(contentHeight, min(7, available))
	}
	popupHeight := contentHeight + 2
	left := max(1, min(width-popupWidth+1, 2))
	if s.popupRight {
		left = max(1, width-popupWidth+1)
	}
	composerTop := height - s.anchorFooterRows() - s.composer + 1
	if s.anchor != nil && s.anchor.active {
		composerTop = s.anchor.height - s.anchor.lines - s.anchor.composer + 1
	}
	top := max(1, composerTop-popupHeight)
	if top+popupHeight > composerTop {
		popupHeight = max(1, composerTop-top)
		contentHeight = max(0, popupHeight-2)
	}
	if contentHeight < 1 {
		return s.clearPopup()
	}
	s.popupContentHeight = contentHeight
	if s.popupPinFirst && contentHeight > 1 {
		if s.selected > 0 && s.selected < s.popupScroll+1 {
			s.popupScroll = s.selected - 1
		}
		if s.selected >= s.popupScroll+contentHeight {
			s.popupScroll = s.selected - contentHeight + 1
		}
	} else {
		if s.selected < s.popupScroll {
			s.popupScroll = s.selected
		}
		if s.selected >= s.popupScroll+contentHeight {
			s.popupScroll = s.selected - contentHeight + 1
		}
	}
	maxScroll := max(0, len(s.suggestions)-contentHeight)
	s.popupScroll = min(max(0, s.popupScroll), maxScroll)

	pal := theme.Current()
	geometryChanged := s.popupHeight > 0 && (s.popupTop != top || s.popupLeft != left || s.popupWidth != popupWidth || s.popupHeight != popupHeight)
	frameRestored := false
	if geometryChanged && s.paintOverlay == nil && s.restoreRegion != nil {
		s.restoreRegion(s.popupTop, s.popupLeft, s.popupWidth, s.popupHeight)
		frameRestored = true
	} else if geometryChanged && s.paintOverlay == nil && s.restore != nil {
		// A resized popup used to blank its old full terminal rows. Repaint the
		// owning frame, then put the current draft back before drawing the card.
		composerRows := slices.Clone(s.composerRows)
		cursorRow, cursorCol := s.row, s.col
		s.restore()
		s.restoreComposer(composerRows, cursorRow, cursorCol, height)
		frameRestored = true
	}
	var b strings.Builder
	b.WriteString("\x1b7")
	if geometryChanged && s.paintOverlay == nil && !frameRestored {
		bg := ""
		if s.color {
			bg = themeBackgroundFor(s.composer > 0)
		}
		for r := s.popupTop; r < s.popupTop+s.popupHeight; r++ {
			fmt.Fprintf(&b, "\x1b[%d;%dH%s%s\x1b[0m", r, s.popupLeft, bg, strings.Repeat(" ", s.popupWidth))
		}
	}
	newRows := make([]string, popupHeight)
	border := "\x1b[" + pal.MenuFG + ";" + pal.MenuBG + "m"
	selectedFG, selectedBG := pal.MenuSelectedFG, pal.MenuSelectedBG
	selectedStyle := "\x1b[" + selectedFG + ";" + selectedBG + "m"
	title := truncatePlain(singleLine(s.popupTitle), popupWidth-2)
	leftBorder := max(0, (popupWidth-2-visibleWidth(title))/2)
	newRows[0] = border + "╭" + strings.Repeat("─", leftBorder) + title + strings.Repeat("─", popupWidth-2-leftBorder-visibleWidth(title)) + "╮\x1b[0m"
	for i := 0; i < contentHeight; i++ {
		idx := s.popupScroll + i
		if s.popupPinFirst && i == 0 {
			idx = 0
		}
		text := ""
		style, bg := border, pal.MenuBG
		if idx == s.selected {
			style, bg = selectedStyle, selectedBG
		}
		if idx < len(s.suggestions) {
			item := s.suggestions[idx]
			mark := " "
			if idx == s.selected {
				mark = "›"
			}
			if item.Disabled {
				mark += "×"
				style = "\x1b[" + pal.Muted + ";" + bg + "m"
			} else {
				mark += " "
			}
			text = truncatePlain(mark+singleLine(item.Label), popupWidth-4)
		}
		fill := popupWidth - 2 - visibleWidth(text)
		newRows[i+1] = style + "│" + text + strings.Repeat(" ", max(0, fill)) + border + "│\x1b[0m"
	}
	if len(s.suggestions) > contentHeight {
		thumb := max(1, contentHeight*contentHeight/len(s.suggestions))
		track := contentHeight - thumb
		pos := 0
		if track > 0 && len(s.suggestions) > 1 {
			// Anchor the thumb to the selected item, with exact endpoints: the
			// first completion is at the top and the last is at the bottom.
			pos = (track*s.selected + (len(s.suggestions)-1)/2) / (len(s.suggestions) - 1)
		}
		// Draw a full-cell thumb centered on the thin right border.
		thumbStyle := "\x1b[1;" + pal.MenuFG + ";" + pal.MenuBG + "m"
		for row := pos; row < pos+thumb; row++ {
			index := 1 + row
			newRows[index] = strings.TrimSuffix(newRows[index], "│\x1b[0m") + thumbStyle + "█\x1b[0m"
		}
	}
	newRows[popupHeight-1] = border + "╰" + strings.Repeat("─", popupWidth-2) + "╯\x1b[0m"
	// Compose a bordered tooltip over the list so it moves and disappears with
	// the selected item and uses the same repaint/restore path as the menu.
	if s.popupDetail != "" && contentHeight >= 3 {
		selectedRow := s.selected - s.popupScroll + 1
		if s.popupPinFirst && s.selected == 0 {
			selectedRow = 1
		}
		if selectedRow >= 1 && selectedRow <= contentHeight {
			below, above := contentHeight-selectedRow, selectedRow-1
			space := below
			if below < 3 && above > below {
				space = above
			}
			if space >= 3 {
				tipWidth := min(popupWidth-2, max(12, min(54, visibleWidth(singleLine(s.popupDetail))+4)))
				wrapped := strings.Split(ansi.Wrap(singleLine(s.popupDetail), tipWidth-4, ""), "\n")
				maxLines := min(3, space-2)
				if len(wrapped) > maxLines {
					wrapped = append(wrapped[:maxLines-1], ansi.Truncate(strings.Join(wrapped[maxLines-1:], " "), tipWidth-4, "…"))
				}
				tipHeight := len(wrapped) + 2
				row := selectedRow + 1
				if below < tipHeight {
					row = selectedRow - tipHeight
				}
				col := popupWidth - 1 - tipWidth
				style := selectedStyle
				tipRows := []string{"╭" + strings.Repeat("─", tipWidth-2) + "╮"}
				for _, line := range wrapped {
					line = ansi.Truncate(line, tipWidth-4, "…")
					tipRows = append(tipRows, "│ "+line+strings.Repeat(" ", max(0, tipWidth-4-visibleWidth(line)))+" │")
				}
				tipRows = append(tipRows, "╰"+strings.Repeat("─", tipWidth-2)+"╯")
				for i, tip := range tipRows {
					base := newRows[row+i]
					bg := themeBackgroundFor(s.composer > 0)
					prefix := screenCellSlice(base, 0, col, bg)
					suffix := screenCellSlice(base, col+tipWidth, popupWidth, bg)
					newRows[row+i] = prefix + style + tip + "\x1b[0m" + suffix
				}
			}
		}
	}
	if !s.color {
		for i := range newRows {
			newRows[i] = ansi.Strip(newRows[i])
		}
	}
	if s.paintOverlay != nil {
		// Compose with the underlying rows before writing. Directly placing a
		// card over half of a wide glyph lets terminals erase the other half
		// using their default background, leaving black cells outside the card.
		s.presentPopupOverlay(top, left, newRows)
		s.popupRows = newRows
		s.popupTop, s.popupLeft, s.popupWidth, s.popupHeight = top, left, popupWidth, popupHeight
		return nil
	}
	for i, row := range newRows {
		if geometryChanged || i >= len(s.popupRows) || s.popupRows[i] != row || s.popupTop != top || s.popupLeft != left || s.popupWidth != popupWidth {
			fmt.Fprintf(&b, "\x1b[%d;%dH%s", top+i, left, row)
		}
	}
	b.WriteString("\x1b[0m\x1b8")
	_, err := io.WriteString(s.out, b.String())
	s.popupRows = newRows
	s.popupTop, s.popupLeft, s.popupWidth, s.popupHeight = top, left, popupWidth, popupHeight
	return err
}

// Replace both footprints in one paint. Empty rows restore the document
// where the previous card extended beyond the new one.
func (s *screen) presentPopupOverlay(top, left int, rows []string) {
	if s.popupHeight == 0 || (s.popupTop == top && s.popupHeight == len(rows)) {
		s.paintOverlay(top, left, rows)
		return
	}
	start := min(top, s.popupTop)
	end := max(top+len(rows), s.popupTop+s.popupHeight)
	combined := make([]string, end-start)
	copy(combined[top-start:], rows)
	s.paintOverlay(start, left, combined)
}

func (s *screen) restoreComposer(rows []string, row, col, height int) {
	if s.composer <= 0 || len(rows) == 0 {
		return
	}
	top := height - s.anchorFooterRows() - s.composer + 1
	if s.anchor != nil && s.anchor.active {
		top = s.anchor.height - s.anchor.lines - s.anchor.composer + 1
	}
	var frame strings.Builder
	for i := 0; i < min(s.composer, len(rows)); i++ {
		bg := theme.Current().ComposerBG
		if s.composerFocus {
			bg = theme.Current().ComposerFocusBG
		}
		if s.color && bg != "" {
			width, _ := terminalSize(s.fd)
			if s.anchor != nil && s.anchor.active {
				width = s.anchor.width
			}
			fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[%sm%s\x1b[%d;1H%s\x1b[0m", top+i, bg, strings.Repeat(" ", max(0, width)), top+i, rows[i])
		} else {
			fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[2K%s", top+i, rows[i])
		}
	}
	fmt.Fprintf(&frame, "\x1b[%d;1H", top+min(max(0, row), s.composer-1))
	if col > 0 {
		fmt.Fprintf(&frame, "\x1b[%dC", col)
	}
	_, _ = io.WriteString(s.out, frame.String())
	s.composerRows = slices.Clone(rows)
}

func (s *screen) anchorFooterRows() int {
	if s.anchor != nil && s.anchor.active {
		return s.anchor.lines
	}
	return 0
}

// reserve pins up to three header rows and the footer around the scroll pane.
// Reserve the same number of header rows even when the callback is temporarily
// empty, so asynchronous notification changes never move the editing cursor.
func (s *screen) reserve(width, height int) int {
	if s.anchor == nil || height < 1 || width < 1 {
		return height
	}
	var footer []string
	if s.bottom != nil {
		footer = s.bottom(width)
	}
	n := len(footer)
	if n > height-2 {
		n, footer = 0, nil
	}
	t, c := s.header, s.composer
	if t < 0 {
		t = 0
	}
	if c < 0 || t+c+n >= height {
		c = 0
	}
	if n == 0 && c == 0 {
		if s.anchor.active {
			_, _ = io.WriteString(s.out, "\x1b[r")
			s.anchor.active = false
		}
		return height
	}
	top, bottom := t+1, height-n-c
	if bottom < top {
		bottom = top
	}
	changed := !s.anchor.active || s.anchor.width != width || s.anchor.height != height ||
		s.anchor.lines != n || s.anchor.topLines != t || s.anchor.composer != c
	var b strings.Builder
	if changed {
		fmt.Fprintf(&b, "\x1b[%d;%dr\x1b[%d;1H", top, bottom, bottom)
		s.rows, s.row = 0, 0
		s.anchor.width, s.anchor.height, s.anchor.lines, s.anchor.topLines = width, height, n, t
		s.anchor.composer = c
		s.anchor.active = true
	} else {
		b.WriteString("\x1b7")
	}
	for i, line := range footer {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[2K%s", height-n+1+i, line)
	}
	// Composer rows sit between the body and the footer; park the cursor on the
	// first composer row so relative editor drawing starts from a known place.
	cursorRow := bottom
	if c > 0 {
		cursorRow = bottom + 1
	}
	if changed {
		fmt.Fprintf(&b, "\x1b[%d;1H", cursorRow)
	} else {
		b.WriteString("\x1b8")
	}
	_, _ = io.WriteString(s.out, b.String())
	if c > 0 {
		return c
	}
	return height - n - t
}

// A notification is data, not terminal control. Strip escape/control bytes
// before truncating to avoid writing into the scroll pane or wrapping rows.
func safeTopLine(line string, width int) string {
	return truncatePlain(singleLine(stripTerminalControls(line)), max(0, width-1))
}

func appendTopOverlay(frame *strings.Builder, lines []string, width, height int) {
	pal := theme.Current()
	for i, raw := range lines {
		row := i + 1
		if row > height {
			break
		}
		text := " " + safeTopLine(raw, max(0, width-2)) + " "
		column := max(1, width-visibleWidth(text)+1)
		fmt.Fprintf(frame, "\x1b[%d;%dH\x1b[%sm\x1b[%sm%s\x1b[0m", row, column, pal.NoticeBG, pal.NoticeFG, text)
	}
}

func stripTerminalControls(line string) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		if line[i] == '\x1b' {
			i++
			if i < len(line) && line[i] == '[' {
				i++
				for i < len(line) && (line[i] < '@' || line[i] > '~') {
					i++
				}
				if i < len(line) {
					i++
				}
			} else if i < len(line) {
				i++
			}
			continue
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String()
}

func (s *screen) clear() error {
	if s.rows == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteByte('\r')
	moveUp(&b, s.row)
	for i := range s.rows {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString("\x1b[2K")
	}
	moveUp(&b, s.rows-1)
	s.rows, s.row, s.menuRows = 0, 0, 0
	_, err := io.WriteString(s.out, b.String())
	return err
}

// submit replaces the folded draft with its full text in the terminal transcript.
func (s *screen) submit(cells []cell, label func(cell) string, interactive bool) error {
	if interactive {
		hasPaste := slices.ContainsFunc(cells, func(c cell) bool { return c.Paste != nil })
		if !hasPaste && !(len(cells) == 0 && s.placeholder != "" && !s.composerFocus) {
			return s.finish()
		}
		if err := s.clear(); err != nil {
			return err
		}
	}

	pal := theme.Current()
	var content strings.Builder
	var prefix string
	if interactive || s.promptOnSubmit {
		if s.color {
			prefix = "\x1b[" + pal.Prompt + "m" + prompt + "\x1b[0m"
		} else {
			prefix = prompt
		}
	}
	for _, c := range cells {
		switch {
		case c.File != nil:
			content.WriteString(label(c))
		case c.Paste != nil:
			content.WriteString(*c.Paste)
		case c.Image != nil:
			content.WriteString(label(c))
		default:
			content.WriteString(c.Text)
		}
	}
	output := content.String()
	if prefix != "" {
		if s.transcriptOutput {
			output = prefix + strings.ReplaceAll(output, "\n", "\n"+ChatIndent)
		} else {
			width, _ := terminalSize(s.fd)
			output = formatPromptText(prefix, prompt, output, width)
		}
	}
	if s.color && prefix != "" && pal.UserMessage != "" {
		// Preserve the marker's accent while styling only the submitted body.
		output = strings.Replace(output, prefix, prefix+"\x1b["+pal.UserMessage+"m", 1)
		output = strings.ReplaceAll(output, "\n", "\x1b[0m\n\x1b["+pal.UserMessage+"m") + "\x1b[0m"
	}
	output += "\n"
	if interactive {
		output = strings.ReplaceAll(output, "\n", "\r\n")
	}
	if writer, ok := s.out.(interface{ WriteUserMessage([]byte) (int, error) }); ok && s.transcriptOutput && s.color && prefix != "" {
		_, err := writer.WriteUserMessage([]byte(output))
		return err
	}
	_, err := io.WriteString(s.out, output)
	return err
}

func (s *screen) finish() error {
	var b strings.Builder
	if down := s.rows - s.row - 1; down > 0 {
		fmt.Fprintf(&b, "\x1b[%dB", down)
	}
	for range s.menuRows {
		b.WriteString("\r\x1b[2K\x1b[1A")
	}
	b.WriteString("\r\n")
	s.rows, s.row, s.menuRows = 0, 0, 0
	_, err := io.WriteString(s.out, b.String())
	return err
}

func moveUp(w io.Writer, count int) {
	if count > 0 {
		fmt.Fprintf(w, "\x1b[%dA", count)
	}
}

func layout(lead string, cells []cell, cursor, width int, label func(cell) string) (rows []string, row, col int) {
	var line strings.Builder
	x := 0
	indentWidth := min(uniseg.StringWidth(lead), max(0, width-1))
	indent := strings.Repeat(" ", indentWidth)
	newline := func(continuation bool) {
		rows = append(rows, line.String())
		line.Reset()
		x = 0
		if continuation && indentWidth > 0 {
			line.WriteString(indent)
			x = indentWidth
		}
	}
	write := func(text string) {
		var graphemes []string
		g := uniseg.NewGraphemes(text)
		for g.Next() {
			graphemes = append(graphemes, g.Str())
		}
		for _, str := range graphemes {
			w := uniseg.StringWidth(str)
			switch str {
			case "\n":
				newline(true)
				continue
			case "\t":
				w = min(width, 4-x%4)
				str = strings.Repeat(" ", w)
			}
			if w > width {
				str, w = "?", 1
			}
			if x+w > width {
				newline(true)
			}
			line.WriteString(str)
			x += w
		}
	}
	write(lead)
	for i := 0; i <= len(cells); i++ {
		if i == cursor {
			if x == width && (i == len(cells) || cells[i].Text != "\n") {
				newline(true)
			}
			row, col = len(rows), min(x, width-1)
		}
		if i == len(cells) {
			break
		}
		c := cells[i]
		if !c.atomic() {
			if i+1 < len(cells) && isLineStartPunctuation(cells[i+1].Text) &&
				x > indentWidth && x+uniseg.StringWidth(c.Text)+uniseg.StringWidth(cells[i+1].Text) > width {
				// Keep closing punctuation with the preceding grapheme instead
				// of leaving it as the first character on a wrapped line.
				newline(true)
			}
			write(c.Text)
		} else {
			write(label(c))
		}
	}
	return append(rows, line.String()), row, col
}

// formatPromptText emits a prompt and manually wraps its body so continuation
// lines remain aligned under the text after the prompt marker.
func formatPromptText(styledPrefix, plainPrefix, body string, width int) string {
	if width < 1 {
		width = 80
	}
	indentWidth := min(uniseg.StringWidth(plainPrefix), max(0, width-1))
	indent := strings.Repeat(" ", indentWidth)
	var out strings.Builder
	out.WriteString(styledPrefix)
	x := uniseg.StringWidth(plainPrefix)
	newLine := func() {
		out.WriteByte('\n')
		out.WriteString(indent)
		x = indentWidth
	}
	var graphemes []string
	g := uniseg.NewGraphemes(body)
	for g.Next() {
		graphemes = append(graphemes, g.Str())
	}
	for i, text := range graphemes {
		if text == "\n" {
			newLine()
			continue
		}
		glyphWidth := uniseg.StringWidth(text)
		if text == "\t" {
			glyphWidth = min(4, 4-x%4)
			text = strings.Repeat(" ", glyphWidth)
		}
		if glyphWidth > width {
			text, glyphWidth = "?", 1
		}
		if x+glyphWidth > width {
			newLine()
		}
		if i+1 < len(graphemes) && isLineStartPunctuation(graphemes[i+1]) &&
			x > indentWidth && x+glyphWidth+uniseg.StringWidth(graphemes[i+1]) > width {
			newLine()
		}
		out.WriteString(text)
		x += glyphWidth
	}
	return out.String()
}

func isLineStartPunctuation(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Pe, r) || unicode.Is(unicode.Pf, r) {
			return true
		}
		switch r {
		case ',', '.', ';', ':', '!', '?', '%', ')', ']', '}',
			'，', '。', '、', '；', '：', '！', '？', '％', '）', '］', '｝',
			'】', '》', '〉', '」', '』', '〕', '〗', '〙', '〛', '…', '‥', '‼', '⁇', '⁈', '⁉':
			return true
		}
	}
	return false
}

func singleLine(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, text)
}
