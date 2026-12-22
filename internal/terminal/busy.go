package terminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/term"
)

func busyBrowserAction(policy *BrowserPolicy, k key, text string) string {
	if k == 3 {
		return "interrupt"
	}
	return ""
}

// BusyMenuResult describes a picker owned by the busy input loop.
type BusyMenuResult struct {
	Title             string // Empty retains the model picker defaults.
	Back              func() // Called after Escape closes a nested menu; may request its parent.
	Choices           []Choice
	Initial           int
	Select            func(int)
	SelectQuery       func(int, string)
	ToggleFavorite    func(int, bool)
	AlwaysVisibleLast bool
	OnError           func()
}

// BusyPause transfers input ownership after the busy reader acknowledges it.
type BusyPause struct {
	Paused bool
	Ack    chan struct{}
}

// WatchBusyBrowser handles transcript navigation, draft edits, queue submission,
// and interruption while a model is running.
func (e *Editor) WatchBusyBrowser(ctx context.Context, stop <-chan struct{}, pause <-chan BusyPause, before, after func(), interrupt func(), saved *[]Part, uiLock func() func()) error {
	if e == nil || e.in == nil || (e.BrowserPolicy == nil && e.OnScroll == nil && e.OnScrollLines == nil && e.BusyQueue == nil) || e.Transcript == nil || !term.IsTerminal(int(e.in.Fd())) {
		return nil
	}
	fd := int(e.in.Fd())
	e.input.fd = fd
	state, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, state)
	e.startKeyboard()
	defer e.input.keyboard.Stop()
	defer e.enableReaderMouse()()
	_, _ = io.WriteString(e.out, "\x1b[?2004h\x1b[?1004h")
	defer io.WriteString(e.out, "\x1b[?2004l\x1b[?1004l")
	s := screen{out: e.out, fd: e.displayFD(), bottom: e.bottom, top: e.top, anchor: &e.anchor, color: e.Color, placeholder: e.Placeholder, relativeLineNumbers: e.RelativeLineNumbers, header: e.HeaderRows, composer: e.ComposerRows, alwaysControl: !e.ModalEditing, restore: e.RestoreFrame, restoreRegion: e.RestoreRegion, paintOverlay: e.PaintOverlay, paintBody: e.PaintBody}
	if e.BusyPlaceholder != "" {
		s.placeholder = e.BusyPlaceholder
	}
	e.activeScreen = &s
	defer func() { e.closeContextPopup(); e.activeScreen = nil }()
	paused := false
	setPaused := func(next bool) {
		if next != paused {
			if next {
				e.input.keyboard.Stop()
			} else {
				e.input.keyboard.Start()
			}
			paused = next
		}
	}
	d := newDraft(*saved)
	s.expanded = e.composerExpanded
	defer func() { e.composerExpanded = s.expanded }()
	selectionAnchor := -1
	defer func() { *saved = d.parts() }()
	selected, dismissed := 0, ""
	var menuWait <-chan BusyMenuResult
	var menu *BusyMenuResult
	menuSelected := 0
	menuQuery := ""
	favoritesOnly := false
	var menuFiltered []int
	var explicitSearch bool
	filterMenu := func() {
		menuFiltered = nil
		if menu == nil {
			return
		}
		for i, choice := range menu.Choices {
			if favoritesOnly && (!choice.Favoritable || !choice.Favorite) {
				continue
			}
			text := choice.Label + " " + choice.Search + " " + choice.Detail + " " + choice.Right
			if (menu.AlwaysVisibleLast && i == len(menu.Choices)-1) || len(filterOptionIndices([]string{text}, menuQuery)) != 0 {
				menuFiltered = append(menuFiltered, i)
			}
		}
		menuSelected = min(menuSelected, max(0, len(menuFiltered)-1))
	}
	closeMenu := func() {
		menu, menuWait = nil, nil
		menuQuery = ""
		favoritesOnly = false
		s.popupTabs = [2]string{}
		s.popupFavoriteTab = false
		menuFiltered = nil
		s.popupQuery = ""
		s.popupTitle, s.popupControls, s.popupSearchHint = "", "", ""
		s.popupScroll = 0
		s.pickerKeys, explicitSearch = false, false
		s.popupLarge = false
		s.popupChoices = nil
		s.suggestions = nil
		_ = s.clearPopup()
	}
	defer func() { unlock := uiLock(); closeMenu(); unlock() }()
	preferredColumn := -1
	drawDraft := func(complete bool) error {
		unlock := uiLock()
		defer unlock()
		if e.OnThemeTick != nil {
			e.OnThemeTick()
		}
		if e.ComposerRows == 0 {
			return nil
		}
		s.suggestions = nil
		if !e.ModalEditing && menu == nil && complete && e.Suggest != nil && selectionAnchor < 0 && d.plainSingleLine() && d.pos == len(d.cells) {
			current := d.plainText()
			if current != dismissed {
				s.suggestions = e.Suggest(current)
			}
		}
		selected = min(selected, max(0, len(s.suggestions)-1))
		s.selected = selected
		lead := prompt
		if !e.BusyStarted.IsZero() && e.BusyLabel != "" {
			elapsed := time.Since(e.BusyStarted)
			frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
			lead = string(frames[int(elapsed/(120*time.Millisecond))%len(frames)]) + " "
			s.busySuffix = fmt.Sprintf(" · %.1fs", elapsed.Seconds())
			if len(d.cells) == 0 {
				s.busySuffix = e.BusyLabel + s.busySuffix
			}
		}
		s.selectionStart, s.selectionEnd = 0, 0
		if selectionAnchor >= 0 {
			s.selectionStart, s.selectionEnd = min(selectionAnchor, d.pos), max(selectionAnchor, d.pos)
		}
		s.passiveCursor = e.ModalEditing && !s.composerFocus
		s.steadyCursor = true
		if err := s.redraw(lead, d.cells, d.pos, e.draftLabel); err != nil {
			return err
		}
		if menu != nil {
			s.suggestions = make([]Completion, len(menuFiltered))
			s.popupChoices = make([]Choice, len(menuFiltered))
			for i, index := range menuFiltered {
				choice := menu.Choices[index]
				s.suggestions[i] = Completion{Label: choice.Label}
				s.popupChoices[i] = choice
			}
			if len(menuFiltered) == 0 {
				empty := "No matches"
				if menu.Title == "" {
					empty = "No matching models"
				}
				s.suggestions = []Completion{{Label: empty}}
				s.popupChoices = []Choice{{Label: empty}}
			}
			s.popupQuery = menuQuery
			s.pickerKeys = menuQuery == "" && !explicitSearch
			if explicitSearch {
				s.popupQuery = "/" + menuQuery
			}
			s.popupLarge = true
			s.popupTitle, s.popupSearchHint = menu.Title, "Search..."
			if menu.Title == "" {
				s.popupTitle, s.popupSearchHint = "Switch model", "Search models or providers..."
			}
			s.popupControls = "↑↓ Move · Enter Select"
			if menu.ToggleFavorite != nil {
				s.popupTabs = [2]string{"All", "Favorites"}
				s.popupFavoriteTab = favoritesOnly
				s.popupControls += " · Ctrl+F Favorite · Tab Filter"
			}
			if menu.Back != nil {
				s.popupControls += " · Esc Back"
			} else {
				s.popupControls += " · Esc Cancel"
			}
			s.selected = menuSelected
			return s.drawPopup(nil, s.lastWidth, s.lastHeight)
		}
		return nil
	}
	repaint := func() error { return drawDraft(true) }
	if err := repaint(); err != nil {
		return err
	}
	interruptOrClear := func() {
		selectionAnchor = -1
		if len(d.cells) > 0 {
			d = draft{}
			s.composerRows = nil
			_ = drawDraft(false)
			return
		}
		if interrupt != nil {
			interrupt()
		}
	}
	openReader := func(initial key) error {
		if before != nil {
			before()
		}
		previousTranscript, previousExport := e.Transcript, e.TranscriptExport
		e.Transcript, e.TranscriptExport = previousTranscript, nil
		browseErr := e.browseTranscriptUntil(fd, pause, stop, interruptOrClear, initial, func() error { return drawDraft(false) })
		e.Transcript, e.TranscriptExport = previousTranscript, previousExport
		if e.resumeReader != nil && e.InAltScreen {
			return browseErr
		}
		if !e.InAltScreen {
			s.composerRows = nil
			s.popupRows = nil
			s.popupHeight = 0
			e.PaintTop()
		}
		if after != nil {
			after()
		}
		if e.resumeReader != nil {
			return nil
		}
		return browseErr
	}
	modal := e.ModalEditing && e.BrowserPolicy != nil
	normal, initial := modal, keyIgnore
	for {
		if !paused && e.OnThemeTick != nil {
			unlock := uiLock()
			changed := e.OnThemeTick()
			unlock()
			if changed {
				if err := repaint(); err != nil {
					return err
				}
			}
		}
		if !paused && e.BusyMenu != nil {
			if requested := e.BusyMenu(); requested != nil {
				unlock := uiLock()
				closeMenu()
				unlock()
				menuWait = requested
			}
		}
		if menuWait != nil {
			select {
			case result, ok := <-menuWait:
				menuWait = nil
				if ok && result.OnError != nil {
					result.OnError()
					if err := repaint(); err != nil {
						return err
					}
				} else if ok && len(result.Choices) > 0 {
					menu = &result
					menuSelected = min(max(0, result.Initial), len(result.Choices)-1)
					filterMenu()
					if err := repaint(); err != nil {
						return err
					}
				}
			default:
			}
		}
		if paused {
			// The prompt owns input until it explicitly releases it. In
			// particular, cancellation must not restore terminal state under it.
			select {
			case request := <-pause:
				setPaused(request.Paused)
				if request.Ack != nil {
					close(request.Ack)
				}
				continue
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-stop:
			return nil
		case request := <-pause:
			if request.Paused {
				unlock := uiLock()
				closeMenu()
				unlock()
			}
			setPaused(request.Paused)
			if request.Ack != nil {
				close(request.Ack)
			}
			continue
		default:
		}
		if normal && menu == nil && menuWait == nil {
			s.composerFocus = false
			s.composerRows = nil
			if err := drawDraft(false); err != nil {
				return err
			}
			err := openReader(initial)
			initial = keyIgnore
			if errors.Is(err, errBusyBrowserPaused) {
				setPaused(true)
				var p busyPauseError
				if errors.As(err, &p) && p.request.Ack != nil {
					close(p.request.Ack)
				}
				continue
			}
			if err != nil {
				return err
			}
			if e.resumeReader != nil {
				return nil
			}
			normal = false
			s.composerFocus = true
			s.composerRows = nil
			if err := repaint(); err != nil {
				return err
			}
			// Poll for a reader command's menu before consuming buffered keys.
			continue
		}
		if e.input.r.Buffered() == 0 {
			ready, waitErr := waitTerminalInput(fd, 75*time.Millisecond)
			if waitErr != nil {
				return waitErr
			}
			if !ready {
				w, h := e.Size()
				if s.busySuffix != "" || w != s.lastWidth || h != s.lastHeight {
					if err := repaint(); err != nil {
						return err
					}
				}
				continue
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-stop:
			return nil
		case request := <-pause:
			if request.Paused {
				unlock := uiLock()
				closeMenu()
				unlock()
			}
			setPaused(request.Paused)
			if request.Ack != nil {
				close(request.Ack)
			}
			continue
		default:
		}
		k, text, readErr := e.input.nextRawForPrompt(e.BusyQueue != nil && menu == nil && menuWait == nil && len(s.suggestions) == 0)
		if readErr != nil {
			return readErr
		}
		if k == keyKeyboardReport {
			continue
		}
		if menu != nil || menuWait != nil {
			if k == 3 {
				unlock := uiLock()
				closeMenu()
				unlock()
				interruptOrClear()
				continue
			}
			if k == 0x1b {
				current := menu
				unlock := uiLock()
				closeMenu()
				unlock()
				if current != nil && current.Back != nil {
					current.Back()
				}
				if err := repaint(); err != nil {
					return err
				}
				continue
			}
			if menu != nil {
				if k == keyText && s.pickerKeys {
					if text == "/" {
						explicitSearch = true
						text = ""
					} else if index := s.pickerIndex(text); index >= 0 && index < len(menuFiltered) {
						menuSelected, k = index, '\r'
					}
				}
				if k == keyMousePress {
					index := s.popupMouseIndex(text)
					if index < 0 || index >= len(menuFiltered) {
						continue
					}
					menuSelected, k = index, '\r'
				}
				switch k {
				case keyWheelUp:
					menuSelected = max(0, menuSelected-1)
				case keyWheelDown:
					menuSelected = min(max(0, len(menuFiltered)-1), menuSelected+1)
				case '\t', keyLeft, keyRight:
					if menu.ToggleFavorite == nil {
						continue
					}
					favoritesOnly = k == keyRight || k == '\t' && !favoritesOnly
					menuSelected = 0
					filterMenu()
				case 6:
					if len(menuFiltered) > 0 {
						index := menuFiltered[menuSelected]
						choice := &menu.Choices[index]
						if choice.Favoritable && menu.ToggleFavorite != nil {
							choice.Favorite = !choice.Favorite
							menu.ToggleFavorite(index, choice.Favorite)
							filterMenu()
						}
					}
				case keyUp:
					if len(menuFiltered) > 0 {
						menuSelected = (menuSelected + len(menuFiltered) - 1) % len(menuFiltered)
					}
				case keyDown:
					if len(menuFiltered) > 0 {
						menuSelected = (menuSelected + 1) % len(menuFiltered)
					}
				case 8, 127:
					if menuQuery == "" {
						explicitSearch = false
					}
					if query := []rune(menuQuery); len(query) > 0 {
						menuQuery = string(query[:len(query)-1])
						menuSelected = 0
						filterMenu()
					}
				case '\r', '\n':
					if len(menuFiltered) == 0 {
						break
					}
					choose, chooseQuery := menu.Select, menu.SelectQuery
					query := menuQuery
					index := menuFiltered[menuSelected]
					unlock := uiLock()
					closeMenu()
					unlock()
					if chooseQuery != nil {
						chooseQuery(index, query)
					} else if choose != nil {
						choose(index)
					}
				case keyText, keyPaste:
					if text != "" {
						menuQuery += singleLine(text)
						menuSelected = 0
						filterMenu()
					}
				}
				if err := repaint(); err != nil {
					return err
				}
			}
			continue
		}
		if k == keyFocusIn || k == keyFocusOut {
			if k == keyFocusIn {
				s.composerRows = nil
				s.popupRows = nil
				if err := repaint(); err != nil {
					return err
				}
			}
			continue
		}
		if k == keyBrowse {
			continue
		}
		if e.contextPopupHeight > 0 && (k == keyWheelUp || k == keyWheelDown) {
			unlock := uiLock()
			handled := e.scrollContextPopup(k, text)
			unlock()
			if handled {
				continue
			}
		}
		if k == 0x1b && e.contextPopupHeight > 0 {
			unlock := uiLock()
			e.closeContextPopup()
			unlock()
			continue
		}
		if k != keyMousePress && k != keyMouseRelease && k != keyMouseDrag && e.contextPopupHeight > 0 {
			unlock := uiLock()
			e.closeContextPopup()
			unlock()
		}
		if k == 0x1b {
			e.wheelScrollInterrupted(k)
		}
		if k != keyWheelUp && k != keyWheelDown && k != 0x1b {
			e.wheelSuppressedUntil = time.Time{}
		}
		if s.toggleComposer(k, text) {
			if err := repaint(); err != nil {
				return err
			}
			continue
		}
		if k == keyIgnore {
			continue
		}
		if s.scrollComposer(k, text) {
			if err := repaint(); err != nil {
				return err
			}
			continue
		}
		if k != keyWheelUp && k != keyWheelDown && k != keyIgnore {
			s.manualScroll = false
		}
		if k == 15 && e.BusyHotkey != nil && e.BusyHotkey(byte(k)) {
			continue
		}
		if k == keyMousePress || k == keyMouseDrag || k == keyMouseRelease {
			unlock := uiLock()
			e.handleTranscriptMouse(k, text)
			unlock()
			continue
		}
		if e.BrowserPolicy != nil && e.startsReading(k, len(s.suggestions) > 0) {
			if modal {
				normal, initial = true, k
				continue
			}
			err := openReader(k)
			if errors.Is(err, errBusyBrowserPaused) {
				setPaused(true)
				var p busyPauseError
				if errors.As(err, &p) && p.request.Ack != nil {
					close(p.request.Ack)
				}
				continue
			}
			if err != nil || e.resumeReader != nil {
				return err
			}
			if err := repaint(); err != nil {
				return err
			}
			continue
		}
		if (k == keyWheelUp || k == keyWheelDown) && e.scrollChat(k) {
			continue
		}
		if len(s.suggestions) > 0 {
			switch k {
			case keyUp:
				selected = (selected + len(s.suggestions) - 1) % len(s.suggestions)
				if err := repaint(); err != nil {
					return err
				}
				continue
			case keyDown:
				selected = (selected + 1) % len(s.suggestions)
				if err := repaint(); err != nil {
					return err
				}
				continue
			case '\t', '\r', '\n':
				d.recall(s.suggestions[selected].Value)
				dismissed = d.plainText()
				selected = 0
				if k == '\t' {
					if err := repaint(); err != nil {
						return err
					}
					continue
				}
			case 0x1b:
				dismissed = d.plainText()
				if err := repaint(); err != nil {
					return err
				}
				continue
			}
		}
		if e.scrollChat(k) {
			continue
		}
		if e.BusyQueue != nil && k != 3 && k != 0x1b {
			shift := k == keyShiftLeft || k == keyShiftRight || k == keyShiftUp || k == keyShiftDown || k == keyShiftHome || k == keyShiftEnd
			if shift {
				if selectionAnchor < 0 {
					selectionAnchor = d.pos
				}
				switch k {
				case keyShiftLeft:
					d.pos = max(0, d.pos-1)
				case keyShiftRight:
					d.pos = min(len(d.cells), d.pos+1)
				case keyShiftHome:
					d.lineStart()
				case keyShiftEnd:
					d.lineEnd()
				case keyShiftUp, keyShiftDown:
					width, _ := e.Size()
					if s.draftWidth > 0 {
						width = s.draftWidth
					}
					direction := -1
					if k == keyShiftDown {
						direction = 1
					}
					moveDraftVertical(&d, prompt, width, e.draftLabel, direction, &preferredColumn)
				}
				if err := repaint(); err != nil {
					return err
				}
				continue
			}
			if k == keySelectAll {
				selectionAnchor, d.pos = 0, len(d.cells)
				if err := repaint(); err != nil {
					return err
				}
				continue
			}
			if k == keyCopySelection {
				if selectionAnchor >= 0 {
					e.copyDraftSelection(d.cells[min(selectionAnchor, d.pos):max(selectionAnchor, d.pos)])
				}
				continue
			}
			if selectionAnchor >= 0 {
				start, end := min(selectionAnchor, d.pos), max(selectionAnchor, d.pos)
				switch k {
				case keyText, keyPaste, keyNewline, keyFollowUp, '\t', 8, 127, 4, keyDelete:
					if start != end {
						d.deleteRange(start, end)
						d.pos = start
						if k == 8 || k == 127 || k == 4 || k == keyDelete {
							selectionAnchor = -1
							if err := repaint(); err != nil {
								return err
							}
							continue
						}
					}
				case keyLeft, keyRight:
					if start != end {
						if k == keyLeft {
							d.pos = start
						} else {
							d.pos = end
						}
						selectionAnchor = -1
						if err := repaint(); err != nil {
							return err
						}
						continue
					}
				}
				selectionAnchor = -1
			}
			if k == keyUp || k == keyDown {
				width, _ := e.Size()
				if s.draftWidth > 0 {
					width = s.draftWidth
				}
				direction := -1
				if k == keyDown {
					direction = 1
				}
				moveDraftVertical(&d, prompt, width, e.draftLabel, direction, &preferredColumn)
				if err := repaint(); err != nil {
					return err
				}
				continue
			}
			preferredColumn = -1
			if !e.ModalEditing && (k == '\r' || k == '\n' || k == keyFollowUp) && d.plainSingleLine() {
				command := d.plainText()
				name, _, _ := strings.Cut(command, " ")
				if strings.HasPrefix(name, "/") && !strings.Contains(name[1:], "/") && command != "/queue restore" {
					if e.BusyCommand != nil {
						e.BusyCommand(command)
						d = newDraft(nil)
						dismissed = ""
					}
					if err := repaint(); err != nil {
						return err
					}
					continue
				}
			}
			if k == keyText || k == keyPaste || k == 127 || k == keyBackspace {
				dismissed = ""
				selected = 0
			}
			e.busyKeyDraft(k, text, &d)
			if modal && (k == '\r' || k == '\n' || k == keyFollowUp) && len(d.cells) == 0 {
				normal = true
				continue
			}
			if err := repaint(); err != nil {
				return err
			}
			continue
		}

		switch busyBrowserAction(e.BrowserPolicy, k, text) {
		case "interrupt":
			e.input.alt = false
			interruptOrClear()
			continue
		}
		if k == 0x1b {
			continue // Escape never interrupts a generation.
		}
		if k != keyIgnore {
			e.input.enqueue(k, text)
		}
	}
}

// DiscardQueuedBusyInput clears keys typed while the model was active before
// presenting a security-sensitive confirmation prompt.
func (e *Editor) DiscardQueuedBusyInput() {
	if e != nil {
		e.input.discardPending()
	}
}

// BeginBusyInput disables echo while the model is running. Restore and discard
// keys typed while busy before the editor accepts another prompt.
func (e *Editor) BeginBusyInput() (func(), error) {
	if e == nil || e.in == nil || !term.IsTerminal(int(e.in.Fd())) {
		return func() {}, nil
	}
	fd := int(e.in.Fd())
	restore, err := busyTerminal(fd)
	if err != nil {
		return nil, err
	}
	return func() {
		e.input.r.Reset(e.in)
		restore()
	}, nil
}
