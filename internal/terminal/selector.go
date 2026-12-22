package terminal

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
	"golang.org/x/term"
)

// Choice keeps searchable session text out of the rendered label.
type Choice struct {
	Label        string
	Search       string
	Sort         string
	Right        string
	Detail       string
	TableColumns []string // Optional complete row for a multi-column picker.
	Columns      []string
	Current      bool
	Favorite     bool
	Favoritable  bool
	SearchLazy   func() string
	FavoriteKey  string
}

// MenuOptions describes the controls shown in a temporary picker.
type MenuOptions struct {
	SearchHint, Empty, Controls, SortHint string
	SortLabels                            [3]string
	Sortable                              bool
	Large                                 bool // Centered, spacious picker with a fixed details area.
	Standalone                            bool // Show a popup before the chat composer is active.
	ColumnHeaders                         []string
	SessionColumns                        bool            // Prioritize type, title, model and time.
	Fork                                  func(index int) // Ctrl+Enter or Ctrl+T accepts the row for a fork.
	ToggleFavorite                        func(index int, favorite bool) error
	FavoriteTabs                          [2]string
	Refresh                               func() bool // Refreshes live row values on the terminal input thread.
}

func (e *Editor) SelectMenu(title string, items []Choice, menu MenuOptions, initial ...int) (int, error) {
	return e.selectItemsInlineMode(title, items, !menu.Sortable, true, menu, initial...)
}

// WithRightHint marks a final label segment for right-aligned display.
func WithRightHint(label, hint string) string {
	if hint == "" {
		return label
	}
	return label + "\x00" + hint
}

// Select presents a keyboard-driven list using the same input buffer as Read.
// Up/Down or Ctrl-P/Ctrl-N moves (wrapping at ends), typing filters options,
// Backspace edits the filter, Enter accepts, Esc cancels,
// Interactive choices use a temporary popup, including before the composer exists.
func (e *Editor) Select(title string, options []string, initial ...int) (int, error) {
	items := make([]Choice, len(options))
	for i, option := range options {
		items[i] = Choice{Label: option}
	}
	return e.selectItemsInlineMode(title, items, true, true, MenuOptions{}, initial...)
}

// SelectSetup presents a centered popup before the chat composer is active.
func (e *Editor) SelectSetup(title string, options []string) (int, error) {
	items := make([]Choice, len(options))
	for i, option := range options {
		items[i] = Choice{Label: option}
	}
	return e.selectItemsInlineMode(title, items, true, true, MenuOptions{Large: true, Standalone: true})
}

// SelectSetting shows a temporary picker; the command prints its final status.
func (e *Editor) SelectSetting(title string, options []string, initial ...int) (int, error) {
	items := make([]Choice, len(options))
	for i, option := range options {
		items[i] = Choice{Label: option}
	}
	return e.SelectSettingItems(title, items, initial...)
}

// SelectSettingItems shows structured setting labels and current values.
func (e *Editor) SelectSettingItems(title string, items []Choice, initial ...int) (int, error) {
	return e.selectItemsInlineMode(title, items, true, true, MenuOptions{}, initial...)
}

// SelectItems searches both visible labels and the additional item text.
func (e *Editor) SelectItems(title string, items []Choice, initial ...int) (int, error) {
	return e.selectItemsInlineMode(title, items, false, true, MenuOptions{}, initial...)
}

// SelectSessions supports recent and alphabetical session ordering.
func (e *Editor) SelectSessions(title string, items []Choice, initial ...int) (int, error) {
	return e.selectItemsInlineMode(title, items, false, true, MenuOptions{Sortable: true}, initial...)
}

func (e *Editor) selectItemsInlineMode(title string, items []Choice, wrap, quiet bool, menu MenuOptions, initial ...int) (int, error) {
	if quiet {
		menu.Large = true
		menu.Standalone = menu.Standalone || !e.anchor.active || e.MenuCommand == ""
	}
	e.MenuBackRequested = false
	options := make([]string, len(items))
	searchText := make([]string, len(items))
	for i, item := range items {
		options[i] = item.Label
		if item.Right != "" {
			options[i] += "\x00" + item.Right
		}
		searchText[i] = strings.ReplaceAll(options[i], "\x00", " ")
		searchText[i] += " " + item.Search + " " + item.Detail
	}
	if len(options) == 0 {
		return -1, errors.New("no choices available")
	}
	initialIdx := 0
	if len(initial) != 0 {
		initialIdx = min(max(initial[0], 0), len(options)-1)
	}
	filter := filterOptionIndices
	if wrap {
		filter = filterLabels
	}
	lazyLoaded := false
	baseFilter := filter
	filter = func(labels []string, query string) []int {
		if query != "" && !lazyLoaded {
			for i, item := range items {
				if item.SearchLazy != nil {
					searchText[i] += " " + item.SearchLazy()
				}
			}
			lazyLoaded = true
		}
		return baseFilter(labels, query)
	}
	filtered := filter(searchText, "")
	sortMode := 0
	applySort := func(indices []int, sortMode int) []int {
		result := append([]int(nil), indices...)
		if menu.ToggleFavorite != nil {
			sort.SliceStable(result, func(i, j int) bool {
				return items[result[i]].Favorite && !items[result[j]].Favorite
			})
		}
		if !menu.Sortable || sortMode == 0 {
			return result
		}
		sort.SliceStable(result, func(i, j int) bool {
			left, right := items[result[i]].Sort, items[result[j]].Sort
			if left == "" {
				left = options[result[i]]
			}
			if right == "" {
				right = options[result[j]]
			}
			left, right = strings.ToLower(left), strings.ToLower(right)
			if sortMode == 2 {
				return left > right
			}
			return left < right
		})
		return result
	}
	filtered = applySort(filtered, sortMode)
	selected := 0
	for i, index := range filtered {
		if index == initialIdx {
			selected = i
			break
		}
	}
	return e.selectItemsInline(title, items, options, searchText, filtered, selected, wrap, quiet, menu, sortMode, applySort, filter)
}

func (e *Editor) selectItemsInline(title string, items []Choice, options, searchText []string, filtered []int, selected int, wrap, quiet bool, menu MenuOptions, sortMode int, applySort func([]int, int) []int, filter func([]string, string) []int) (int, error) {
	if e.in == nil || !term.IsTerminal(int(e.in.Fd())) {
		return -1, errors.New("interactive selection requires a terminal")
	}
	fd := int(e.in.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return -1, err
	}
	defer term.Restore(fd, state)
	e.input.fd, e.input.alt = fd, false

	width, height := e.Size()
	if top, bottom := e.BodyRegion(); top > 0 && bottom >= top {
		height = bottom - top + 1
		if !quiet && e.InlineSelection == nil {
			fmt.Fprintf(e.out, "\x1b[%d;1H", bottom)
		}
	}
	line := func(text string) string { return truncatePlain(singleLine(ansi.Strip(text)), max(1, width-1)) }
	titleLines := strings.Split(strings.ReplaceAll(title, "\r\n", "\n"), "\n")
	showDetails := false
	for _, item := range items {
		if item.Detail != "" {
			showDetails = true
			break
		}
	}
	panel := quiet && height >= 4 && len(titleLines) == 1
	popup := quiet
	title = strings.Join(titleLines, " · ")
	explicitSearch := false
	docked := false
	details := showDetails && panel && height >= 6 && !docked
	if popup {
		_, height = e.Size()
	}
	favoritesOnly := false
	if menu.ToggleFavorite != nil {
		baseFilter := filter
		filter = func(labels []string, query string) []int {
			indices := baseFilter(labels, query)
			if !favoritesOnly {
				return indices
			}
			result := indices[:0]
			for _, i := range indices {
				if items[i].Favoritable && items[i].Favorite {
					result = append(result, i)
				}
			}
			return result
		}
	}
	chrome := min(len(titleLines), max(1, height-3)) + 1
	if panel {
		chrome = 3 // heading, search, keyboard help
		if details {
			chrome++
		}
	}
	visible := max(1, min(10, len(options), height-chrome))
	start, query := 0, ""
	var rows []string
	rendered := false
	var popupScreen screen
	if !e.InAltScreen && !e.readerMouse {
		_, _ = io.WriteString(e.out, "\x1b[?1000h\x1b[?1006h")
		defer io.WriteString(e.out, "\x1b[?1006l\x1b[?1000l")
	}
	if popup {
		popupScreen = screen{out: e.out, fd: e.displayFD(), anchor: &e.anchor, color: e.Color, composer: e.ComposerRows, restore: e.RestoreFrame, restoreRegion: e.RestoreRegion, paintOverlay: e.PaintOverlay}
		popupScreen.popupLarge = menu.Large
		popupScreen.popupTitle = title
		popupScreen.popupControls = menu.Controls
		if popupScreen.popupControls == "" {
			popupScreen.popupControls = "↑↓ Move · Enter Select · Esc Back"
		}
		if menu.Sortable && menu.SortHint != "" {
			popupScreen.popupControls += " · " + menu.SortHint
		}
		popupScreen.popupHeaders = menu.ColumnHeaders
		popupScreen.popupSessionColumns = menu.SessionColumns
		popupScreen.popupSearchHint = menu.SearchHint
		if popupScreen.popupSearchHint == "" {
			popupScreen.popupSearchHint = "Type to filter"
		}
		defer func() {
			_, _ = io.WriteString(e.out, "\x1b[?25l\x1b[0 q")
			_ = popupScreen.clearPopup()
			e.PaintBottom()
		}()
	} else if docked {
		defer e.closeCommandMenu()
	} else if e.InlineSelection != nil {
		defer func() { _ = e.InlineSelection(nil, "") }()
	}
	for _, item := range items {
		if item.Current {
			popupScreen.popupCurrent = "✓ " + singleLine(ansi.Strip(item.Label))
			break
		}
	}
	var previousCommand string
	var previousCommandPosition [2]int
	writeRows := func() error {
		if popup {
			if menu.ToggleFavorite != nil {
				popupScreen.popupTabs = menu.FavoriteTabs
				popupScreen.popupFavoriteTab = favoritesOnly
			}
			popupScreen.suggestions = make([]Completion, len(filtered))
			popupScreen.popupChoices = make([]Choice, len(filtered))
			for i, index := range filtered {
				item := items[index]
				popupScreen.popupChoices[i] = item
				label, hint, _ := strings.Cut(item.Label, "\x00")
				if item.Right != "" {
					hint = item.Right
				}
				if item.Current {
					label = "✓ " + label
				}
				if hint != "" {
					label += " (" + hint + ")"
				}
				if menu.Large && item.Detail != "" && item.Detail != item.Label {
					label += "  ·  " + item.Detail
				}
				popupScreen.suggestions[i] = Completion{Label: singleLine(ansi.Strip(label))}
			}
			if len(filtered) == 0 {
				popupScreen.suggestions = []Completion{{Label: "No matches"}}
			}
			popupScreen.selected = selected
			popupScreen.popupQuery = query
			popupScreen.pickerKeys = query == "" && !explicitSearch
			if explicitSearch {
				popupScreen.popupQuery = "/" + query
			}
			popupScreen.popupDetail = ""
			if len(filtered) > 0 {
				popupScreen.popupDetail = singleLine(ansi.Strip(items[filtered[selected]].Detail))
			}
			w, h := e.Size()
			command := strings.TrimSpace(singleLine(ansi.Strip(e.MenuCommand)))
			if query != "" {
				command += " " + singleLine(ansi.Strip(query))
			}
			row := e.anchor.height - e.anchor.lines - max(1, e.anchor.composer) + 1
			if !menu.Standalone && (command != previousCommand || previousCommandPosition != [2]int{row, w}) {
				var frame strings.Builder
				fmt.Fprintf(&frame, "\x1b7\x1b[%d;1H", row)
				fg, bg := documentColors(theme.Current(), e.InAltScreen)
				writeVisibleRow(&frame, ansi.Truncate(command, max(0, w-1), "…"), w, fg, bg)
				frame.WriteString("\x1b8")
				if err := writeSynchronizedFrame(e.out, frame.String()); err != nil {
					return err
				}
				previousCommand, previousCommandPosition = command, [2]int{row, w}
			}
			if err := popupScreen.drawPopup(nil, w, h); err != nil {
				return err
			}
			if popupScreen.popupLargeDrawn {
				queryWidth := visibleWidth(ansi.Truncate(singleLine(ansi.Strip(query)), max(0, popupScreen.popupWidth-5), "…"))
				searchRow := popupScreen.popupTop + 2
				if popupScreen.popupHeight >= 12 {
					searchRow++
				}
				_, err := fmt.Fprintf(e.out, "\x1b[%d;%dH\x1b[5 q\x1b[?25h", searchRow, popupScreen.popupLeft+2+queryWidth)
				return err
			}
			return nil
		}
		if docked {
			return e.drawCommandMenu(query, rows)
		}
		if e.InlineSelection != nil {
			return e.InlineSelection(rows, "")
		}
		var b strings.Builder
		if rendered {
			moveUp(&b, len(rows)-1)
		}
		b.WriteString("\r\x1b[2K")
		b.WriteString(strings.Join(rows, "\r\n\x1b[2K"))
		_, err := io.WriteString(e.out, b.String())
		rendered = true
		return err
	}
	draw := func() error {
		if selected >= len(filtered) {
			selected = max(0, len(filtered)-1)
		}
		if len(filtered) > 0 {
			start = min(max(start, selected-visible+1), selected)
			if start+visible > len(filtered) {
				start = max(0, len(filtered)-visible)
			}
		}
		rows = rows[:0]
		displayTitle := title
		if menu.ToggleFavorite != nil {
			all, favorite := menu.FavoriteTabs[0], menu.FavoriteTabs[1]
			if favoritesOnly {
				favorite = "[" + favorite + "]"
			} else {
				all = "[" + all + "]"
			}
			displayTitle += " · " + all + "  " + favorite + " ←→"
		}
		if panel {
			if popup {
				return writeRows()
			}
			listRows := visible
			if docked && e.PaintBody != nil || !docked && e.InlineSelection != nil {
				// The compositor can reclaim unused rows without scrolling the
				// transcript. Keep the same height while moving within a filter.
				listRows = min(visible, max(1, len(filtered)))
			}
			if docked {
				rows = renderCommandMenu(items, filtered, selected, start, listRows, width-1, menu, sortMode, e.Color)
			} else {
				rows = renderMenuPanel(items, filtered, selected, start, listRows, min(112, width-1), displayTitle, query, menu, sortMode, details, e.Color)
			}
			return writeRows()
		}
		for _, heading := range titleLines[:min(len(titleLines), max(1, height-3))] {
			rows = append(rows, selectorStyle(line(heading), theme.Current().Accent, e.Color))
		}
		status := "↑/↓ · Enter · Esc"
		if menu.Sortable {
			status += " · Ctrl+S [" + []string{"recent", "name ↑", "name ↓"}[sortMode] + "]"
		}
		if query != "" {
			status = fmt.Sprintf("/%s (%d/%d) · %s", query, len(filtered), len(options), status)
		} else if len(filtered) > visible {
			status = fmt.Sprintf("%d/%d · %s", selected+1, len(filtered), status)
		}
		for r := 0; r < visible; r++ {
			text := ""
			idx := start + r
			if len(filtered) == 0 && r == 0 {
				text = "  (no matches)"
			} else if idx < len(filtered) {
				text = formatChoiceRow(options[filtered[idx]], width-1, e.Color, idx == selected)
			}
			rows = append(rows, text)
		}
		rows = append(rows, selectorStyle(line(status), theme.Current().Muted, e.Color))
		return writeRows()
	}

	if quiet && !docked && e.InlineSelection == nil {
		defer func() {
			if rendered {
				_, _ = io.WriteString(e.out, clearSelectorRows(len(rows)))
			}
		}()
	}
	if err := draw(); err != nil {
		return -1, err
	}
	finish := func(message string) error {
		if quiet {
			return nil
		}
		if e.InlineSelection != nil {
			summary := make([]string, 0, len(titleLines)+1)
			for _, heading := range titleLines {
				summary = append(summary, singleLine(ansi.Strip(heading)))
			}
			return e.InlineSelection(nil, strings.Join(append(summary, singleLine(ansi.Strip(message))), "\n"))
		}
		_, err := fmt.Fprintf(e.out, "\r\n%s\r\n", line(message))
		return err
	}
	for {
		if menu.Refresh != nil && !e.input.ready(150) {
			if e.OnIdle != nil {
				e.OnIdle()
			}
			if menu.Refresh() || docked && e.anchor.lines != len(rows) {
				if err := draw(); err != nil {
					return -1, err
				}
			}
			e.PaintTop()
			continue
		}
		k, text, err := e.input.next()
		if err != nil {
			_ = finish("×")
			return -1, err
		}
		if popup && k == keyText && popupScreen.pickerKeys {
			if text == "/" {
				explicitSearch = true
				text = ""
			} else if index := popupScreen.pickerIndex(text); index >= 0 && index < len(filtered) {
				selected, k = index, '\r'
			}
		}
		switch k {
		case keyWheelUp, keyWheelDown:
			if len(filtered) == 0 {
				continue
			}
			if k == keyWheelUp {
				selected = max(0, selected-1)
			} else {
				selected = min(len(filtered)-1, selected+1)
			}
		case keyMousePress:
			if !popup {
				continue
			}
			index := popupScreen.popupMouseIndex(text)
			if index < 0 || index >= len(filtered) {
				continue
			}
			choice := filtered[index]
			label, _, _ := strings.Cut(options[choice], "\x00")
			if err := finish("✓ " + label); err != nil {
				return -1, err
			}
			return choice, nil
		case 6: // Ctrl+F toggles the highlighted favorite without leaving the picker.
			if menu.ToggleFavorite == nil || len(filtered) == 0 {
				continue
			}
			index := filtered[selected]
			if !items[index].Favoritable {
				continue
			}
			favorite := !items[index].Favorite
			if err := menu.ToggleFavorite(index, favorite); err != nil {
				return -1, err
			}
			items[index].Favorite = favorite
			filtered = applySort(filter(searchText, query), sortMode)
			for i, candidate := range filtered {
				if candidate == index {
					selected = i
					break
				}
			}
			selected = min(selected, max(0, len(filtered)-1))
		case keyLeft, keyRight:
			if menu.ToggleFavorite == nil {
				continue
			}
			favoritesOnly = k == keyRight
			filtered = applySort(filter(searchText, query), sortMode)
			selected, start = 0, 0
			popupScreen.popupScroll = 0
		case 19:
			if !menu.Sortable {
				continue
			}
			sortMode = (sortMode + 1) % 3
			filtered = applySort(filter(searchText, query), sortMode)
			selected, start = 0, 0
		case keyUp, 16:
			if selected > 0 {
				selected--
			} else if len(filtered) > 0 && wrap {
				selected = len(filtered) - 1
			}
		case keyDown, 14:
			if selected+1 < len(filtered) {
				selected++
			} else if len(filtered) > 0 && wrap {
				selected = 0
			}
		case keyPageUp, keyPageDown:
			step := visible
			if k == keyPageUp {
				step = -step
			}
			selected = min(max(0, selected+step), max(0, len(filtered)-1))
		case keyCtrlEnter, 20: // Ctrl+T is the fallback for terminals without extended keys.
			if menu.Fork == nil || selected >= len(filtered) {
				continue
			}
			choice := filtered[selected]
			menu.Fork(choice)
			return choice, nil
		case '\r', '\n':
			if len(filtered) == 0 {
				continue
			}
			choice := filtered[selected]
			label, _, _ := strings.Cut(options[choice], "\x00")
			if err := finish("✓ " + label); err != nil {
				return -1, err
			}
			return choice, nil
		case 0x1b, 3, 4:
			if k == 0x1b && quiet && e.anchor.active && e.MenuCommand != "" {
				e.MenuBackRequested = true
			}
			_ = finish("×")
			return -1, errors.New("selection canceled")
		case 8, 127:
			if query == "" {
				explicitSearch = false
			}
			if query != "" {
				_, size := utf8.DecodeLastRuneInString(query)
				query = query[:len(query)-size]
				filtered = applySort(filter(searchText, query), sortMode)
				selected, start = 0, 0
			}
		case keyText, keyPaste:
			if text != "" {
				query += singleLine(text)
				filtered = applySort(filter(searchText, query), sortMode)
				selected, start = 0, 0
			}
		}
		if err := draw(); err != nil {
			return -1, err
		}
	}
}

// The list temporarily takes the footer's place. Reserving those lines
// leaves one composer row between the transcript and the menu.
func (e *Editor) drawCommandMenu(query string, rows []string) error {
	width, height := e.Size()
	s := screen{out: e.out, fd: e.displayFD(), anchor: &e.anchor, header: e.HeaderRows, composer: 1,
		bottom: func(int) []string { return rows }}
	s.reserve(width, height)
	if e.PaintBody != nil {
		e.PaintBody()
	}
	command := strings.TrimSpace(singleLine(ansi.Strip(e.MenuCommand)))
	if query != "" {
		command += " " + singleLine(ansi.Strip(query))
	}
	command = ansi.Truncate(command, max(0, width-1), "…")
	row := e.anchor.height - e.anchor.lines
	_, err := fmt.Fprintf(e.out, "\x1b[%d;1H\x1b[2K%s", row, command)
	return err
}

func (e *Editor) closeCommandMenu() {
	var clear strings.Builder
	for row := e.anchor.height - e.anchor.lines; row <= e.anchor.height; row++ {
		fmt.Fprintf(&clear, "\x1b[%d;1H\x1b[2K", row)
	}
	_, _ = io.WriteString(e.out, clear.String())
	e.PaintBottom()
	if e.PaintBody != nil {
		e.PaintBody()
	}
}

func renderCommandMenu(items []Choice, filtered []int, selected, start, visible, width int, menu MenuOptions, sortMode int, color bool) []string {
	width = max(1, width)
	pal := theme.Current()
	rows := []string{selectorStyle(strings.Repeat("─", width), pal.Muted, color)}
	for row := 0; row < visible; row++ {
		idx := start + row
		switch {
		case len(filtered) == 0 && row == 0:
			empty := menu.Empty
			if empty == "" {
				empty = "No matches"
			}
			rows = append(rows, selectorStyle(ansi.Truncate("  "+empty, width, "…"), pal.Muted, color))
		case idx < len(filtered):
			item := items[filtered[idx]]
			label, hint, _ := strings.Cut(item.Label, "\x00")
			if item.Right != "" {
				hint = item.Right
			}
			line := menuChoiceRow(label, hint, item.Current, width, idx == selected, color)
			if item.Detail != "" && idx == selected {
				room := width - ansi.StringWidth(line)
				if room > 5 {
					line += selectorStyle(ansi.Truncate(" · "+singleLine(ansi.Strip(item.Detail)), room, "…"), pal.Muted, color)
				}
			}
			rows = append(rows, line)
		default:
			rows = append(rows, "")
		}
	}
	controls := menu.Controls
	if controls == "" {
		controls = "↑↓ Move · Enter Select · Esc Back"
	}
	if menu.Sortable && menu.SortHint != "" {
		controls += " · " + menu.SortHint + " " + menu.SortLabels[sortMode]
	}
	return append(rows, selectorStyle(ansi.Truncate(controls, width, "…"), pal.Muted, color))
}

// renderMenuPanel keeps search, selected item details and keyboard help in
// fixed rows so filtering does not move the menu away from the composer.
func renderMenuPanel(items []Choice, filtered []int, selected, start, visible, width int, title, query string, menu MenuOptions, sortMode int, details, color bool) []string {
	width = max(1, width)
	pal := theme.Current()
	text := func(s string, limit int) string {
		return ansi.Truncate(singleLine(ansi.Strip(s)), max(0, limit), "…")
	}
	styled := func(s, style string) string { return selectorStyle(s, style, color) }
	rows := []string{styled(text(title, width), pal.Accent)}
	if menu.SearchHint == "" {
		menu.SearchHint = "Type to filter"
	}
	search := styled("  / ", pal.Accent)
	if query == "" {
		search += styled(text(menu.SearchHint, width-4), pal.Muted)
	} else {
		search += text(query, max(0, width-5)) + styled("▏", pal.Accent)
	}
	rows = append(rows, search)
	for row := 0; row < visible; row++ {
		idx := start + row
		switch {
		case len(filtered) == 0 && row == 0:
			if menu.Empty == "" {
				menu.Empty = "No matches"
			}
			rows = append(rows, styled(text("    "+menu.Empty, width), pal.Muted))
		case idx < len(filtered):
			item := items[filtered[idx]]
			label, hint, _ := strings.Cut(item.Label, "\x00")
			if item.Favoritable {
				if item.Favorite {
					label = "★ " + label
				} else {
					label = "  " + label
				}
			}
			if item.Right != "" {
				hint = item.Right
			}
			rows = append(rows, menuChoiceRow(label, hint, item.Current, width, idx == selected, color))
		default:
			rows = append(rows, "")
		}
	}
	if details {
		detail := ""
		if selected >= 0 && selected < len(filtered) {
			detail = items[filtered[selected]].Detail
		}
		rows = append(rows, styled(text("    "+detail, width), pal.Muted))
	}
	if menu.Controls == "" {
		menu.Controls = "↑↓ Move · Enter Select · Esc Back"
	}
	if menu.Sortable {
		if menu.SortHint == "" {
			menu.SortHint = "Ctrl+S"
			menu.SortLabels = [3]string{"Recent", "A–Z", "Z–A"}
		}
		menu.Controls += " · " + menu.SortHint + " " + menu.SortLabels[sortMode]
	}
	position := fmt.Sprintf("%d/%d", min(selected+1, len(filtered)), len(filtered))
	if len(filtered) != len(items) {
		position += fmt.Sprintf(" · %d", len(items))
	}
	position = " (" + position + ")"
	position = text(position, max(0, width/2))
	instructions := text(menu.Controls, width-visibleWidth(position))
	rows = append(rows, styled(instructions, pal.Muted)+styled(position, pal.Info))
	for i, row := range rows {
		rows[i] = ansi.Truncate(row, width, "")
	}
	return rows
}

func menuChoiceRow(label, hint string, current bool, width int, selected, color bool) string {
	pal := theme.Current()
	marker := "  "
	status := "  "
	if selected {
		marker = "› "
	}
	if current {
		status = "✓ "
	}
	hint = singleLine(ansi.Strip(hint))
	budget := max(0, width-4)
	if hint != "" && budget >= 8 {
		hint = " (" + ansi.Truncate(hint, max(1, budget/3-3), "…") + ")"
	} else {
		hint = ""
	}
	label = ansi.Truncate(singleLine(ansi.Strip(label)), max(0, budget-visibleWidth(hint)), "…")
	if !color || width < 6 {
		return ansi.Truncate(marker+status+label+hint, width, "")
	}
	if selected {
		marker = selectorStyle(marker, pal.Accent, true)
		label = selectorStyle(label, pal.Accent, true)
	}
	return marker + selectorStyle(status, pal.Success, true) + label + selectorStyle(hint, pal.Muted, true)
}

func clearSelectorRows(count int) string {
	var b strings.Builder
	moveUp(&b, count-1)
	b.WriteString("\r\x1b[2K")
	for i := 1; i < count; i++ {
		b.WriteString("\x1b[1B\x1b[2K")
	}
	moveUp(&b, count-1)
	b.WriteByte('\r')
	return b.String()
}

func selectorStyle(text, style string, color bool) string {
	if !color || text == "" {
		return text
	}
	return "\x1b[" + style + "m" + text + "\x1b[0m"
}

func formatChoiceRow(raw string, width int, color, selected bool) string {
	const prefix = 3 // " → " or "   "
	left, hint, _ := strings.Cut(raw, "\x00")
	budget := max(0, width-prefix)
	hint = ansi.Truncate(singleLine(ansi.Strip(hint)), budget/3, "…")
	textBudget := budget
	if hint != "" {
		textBudget -= visibleWidth(hint) + 1
	}
	text := ansi.Truncate(singleLine(ansi.Strip(left)), max(0, textBudget), "…")
	marker := "   "
	if selected {
		marker = selectorStyle(" → ", theme.Current().Accent, color)
		text = selectorStyle(text, "1", color)
	}
	if hint != "" {
		text += strings.Repeat(" ", max(1, budget-ansi.StringWidth(text)-visibleWidth(hint))) + selectorStyle(hint, theme.Current().Muted, color)
	}
	if width < prefix {
		return ansi.Truncate(marker, max(0, width), "")
	}
	return marker + text
}

func splitOptionLabel(text string) (head, tail string, ok bool) {
	if idx := strings.Index(text, " · "); idx > 0 {
		return text[:idx], text[idx:], true
	}
	if idx := strings.Index(text, "  "); idx > 0 {
		return text[:idx], text[idx:], true
	}
	return "", "", false
}

func filterLabels(options []string, query string) []int {
	tokens := strings.Fields(strings.ToLower(query))
	var matches []int
	for i, option := range options {
		label := strings.ToLower(option)
		matched := true
		for _, token := range tokens {
			if !strings.Contains(label, token) {
				matched = false
				break
			}
		}
		if matched {
			matches = append(matches, i)
		}
	}
	return matches
}

func filterOptionIndices(options []string, query string) []int {
	query = strings.TrimSpace(query)
	var pattern *regexp.Regexp
	if strings.HasPrefix(query, "re:") {
		var err error
		pattern, err = regexp.Compile("(?i)" + strings.TrimSpace(strings.TrimPrefix(query, "re:")))
		if err != nil || len(strings.TrimSpace(query[3:])) == 0 {
			return nil
		}
	}
	tokens := searchTokens(strings.ToLower(query))
	indices := make([]int, 0, len(options))
	if pattern == nil && len(tokens) == 0 {
		for i := range options {
			indices = append(indices, i)
		}
		return indices
	}
	for i, opt := range options {
		lower := strings.ToLower(opt)
		if pattern != nil {
			if pattern.MatchString(opt) {
				indices = append(indices, i)
			}
			continue
		}
		matched := true
		for _, tok := range tokens {
			if !matchesSearchToken(lower, tok) {
				matched = false
				break
			}
		}
		if matched {
			indices = append(indices, i)
		}
	}
	return indices
}

func searchTokens(query string) []string {
	if strings.Count(query, "\"")%2 != 0 {
		return strings.Fields(query)
	}
	var tokens []string
	for len(query) > 0 {
		query = strings.TrimSpace(query)
		if query == "" {
			break
		}
		if query[0] == '"' {
			end := strings.IndexByte(query[1:], '"') + 2
			tokens = append(tokens, query[:end])
			query = query[end:]
		} else {
			end := strings.IndexAny(query, " \t\n\"")
			if end < 0 {
				end = len(query)
			}
			tokens = append(tokens, query[:end])
			query = query[end:]
		}
	}
	return tokens
}

func matchesSearchToken(text, token string) bool {
	if strings.HasPrefix(token, "\"") && strings.HasSuffix(token, "\"") {
		phrase := strings.Join(strings.Fields(strings.Trim(token, "\"")), " ")
		return strings.Contains(strings.Join(strings.Fields(text), " "), phrase)
	}
	for _, char := range token {
		index := strings.IndexRune(text, char)
		if index < 0 {
			return false
		}
		text = text[index+utf8.RuneLen(char):]
	}
	return true
}
