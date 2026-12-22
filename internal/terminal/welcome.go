package terminal

import (
	"fmt"
	"io"
	"strings"

	"github.com/iamcheyan/hoshi/internal/theme"
	"golang.org/x/term"
)

// WelcomePage supplies the startup shortcuts and workspace sessions.
type WelcomePage struct {
	Actions                  []string
	Recent, Empty, Workspace string
	Sessions                 []string
}

const welcomeSessionKeys = "abcdeghimp"

// Welcome returns the selected action and, for 'r', the recent session index.
func (e *Editor) Welcome(page WelcomePage) (byte, int, error) {
	if e.in == nil || !term.IsTerminal(int(e.in.Fd())) {
		return 0, -1, fmt.Errorf("interactive selection requires a terminal")
	}
	fd := int(e.in.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return 0, -1, err
	}
	defer term.Restore(fd, state)
	e.input.fd, e.input.alt = fd, false
	fmt.Fprint(e.out, "\x1b[?1049h\x1b[?25l")
	defer fmt.Fprint(e.out, "\x1b[0m\x1b[?1049l\x1b[5 q\x1b[?25h")
	var menu leaderState
	sessionSelected := -1
	popup := screen{out: io.Discard, fd: e.displayFD(), color: e.Color, popupRight: true, popupTitle: " SPC · Commands "}
	var previous []string
	previousWidth := 0
	var cursorVisible bool
	for {
		w, h := e.Size()
		rows, visibleSessions, cursorRow, cursorColumn := welcomeRows(page, w, h, e.Color, sessionSelected)
		bg := ""
		if palette := theme.Current(); e.Color && palette.Background != "" {
			bg = "\x1b[" + palette.Background + "m"
		}
		popup.restoreRegion = func(_, _, _, _ int) {}
		popup.paintOverlay = func(top, left int, overlay []string) {
			for i, line := range overlay {
				row := top + i - 1
				if line != "" && row >= 0 && row < len(rows) {
					rows[row] = composeOverlayRow(rows[row], line, left, w, bg)
				}
			}
		}
		if menu.open {
			menu.prepare(e, &popup, false)
			if err := popup.drawPopup(nil, w, h); err != nil {
				return 0, -1, err
			}
		}
		var frame strings.Builder
		showCursor := !menu.open && cursorRow > 0
		if !showCursor && cursorVisible {
			frame.WriteString("\x1b[?25l")
		}
		for i, row := range rows {
			if w != previousWidth || len(rows) != len(previous) || row != previous[i] {
				fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[0m%s", i+1, bg)
				paletteBG := ""
				if bg != "" {
					paletteBG = theme.Current().Background
				}
				writeVisibleRow(&frame, row, w, "", paletteBG)
			}
		}
		if showCursor {
			fmt.Fprintf(&frame, "\x1b[%d;%dH\x1b[2 q\x1b[?25h", cursorRow, cursorColumn)
		}
		if err := writeSynchronizedFrame(e.out, frame.String()); err != nil {
			return 0, -1, err
		}
		previous, previousWidth, cursorVisible = rows, w, showCursor
		k, text, err := e.input.next()
		if err != nil {
			return 0, -1, err
		}
		if k == 4 {
			return 'q', -1, nil
		}
		if menu.open {
			if command := menu.handle(k, text, popup.suggestions); command != "" {
				e.ReaderCommand = command
				return 'c', -1, nil
			}
			if !menu.open {
				popup.popupHeight, popup.popupScroll = 0, 0
			}
			continue
		}
		if visibleSessions > 0 {
			switch {
			case k == keyDown || k == keyText && text == "j":
				sessionSelected = min(visibleSessions-1, sessionSelected+1)
				continue
			case k == keyUp || k == keyText && text == "k":
				sessionSelected = max(0, min(visibleSessions-1, sessionSelected-1))
				continue
			}
		}
		if k == 27 {
			if sessionSelected >= 0 {
				sessionSelected = -1
				continue
			}
			return 'q', -1, nil
		}
		if k == '\r' || k == '\n' {
			if sessionSelected >= 0 && sessionSelected < visibleSessions {
				return 'r', sessionSelected, nil
			}
			return 'n', -1, nil
		}
		if k != keyText || len(text) != 1 {
			continue
		}
		c := text[0]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		switch {
		case c == ' ' && e.hasLeaderMenu():
			menu.open = true
			continue
		case strings.ContainsRune("nsuq", rune(c)):
			return c, -1, nil
		default:
			if index := strings.IndexByte(welcomeSessionKeys, c); index >= 0 && index < visibleSessions {
				return 'r', index, nil
			}
		}
	}
}

var welcomeLogo = []string{
	"██╗  ██╗ ██████╗ ███████╗██╗  ██╗██╗",
	"██║  ██║██╔═══██╗██╔════╝██║  ██║██║",
	"███████║██║   ██║███████╗███████║██║",
	"██╔══██║██║   ██║╚════██║██╔══██║██║",
	"██║  ██║╚██████╔╝███████║██║  ██║██║",
	"╚═╝  ╚═╝ ╚═════╝ ╚══════╝╚═╝  ╚═╝╚═╝",
}

func welcomeRows(page WelcomePage, width, height int, color bool, selected int) (rows []string, count, cursorRow, cursorColumn int) {
	var lines []string
	palette := theme.Current()
	foreground := palette.Foreground
	paint := func(style, text string) string {
		if !color || style == "" {
			return text
		}
		return "\x1b[" + style + "m" + text + "\x1b[39;22m"
	}
	limit := max(0, width-1)
	center := func(text, style string) {
		text = truncatePlain(singleLine(text), limit)
		lines = append(lines, strings.Repeat(" ", max(0, (width-visibleWidth(text))/2))+paint(style, text))
	}
	if width >= 36 && height >= 17 {
		for _, line := range welcomeLogo {
			center(line, foreground)
		}
	} else {
		center("HOSHI", foreground)
	}
	var shortcuts string
	for _, action := range page.Actions {
		next := strings.TrimSpace(shortcuts + "   " + action)
		if visibleWidth(next) > limit && shortcuts != "" {
			center(shortcuts, foreground)
			shortcuts = action
		} else {
			shortcuts = next
		}
	}
	center(shortcuts, foreground)
	if len(lines)+8 < height {
		lines = append(lines, "")
		center(page.Workspace, palette.Muted)
	}
	lines = append(lines, "")
	listWidth := min(60, limit)
	left := strings.Repeat(" ", max(0, (width-listWidth)/2))
	addList := func(text string) {
		lines = append(lines, left+text)
	}
	addList(paint(foreground, truncatePlain("  "+page.Recent, listWidth)))
	count = min(len(page.Sessions), len(welcomeSessionKeys), max(0, height-len(lines)-1))
	if listWidth < 8 {
		count = 0
	}
	if len(page.Sessions) == 0 {
		addList(paint(palette.Muted, truncatePlain("    "+page.Empty, listWidth)))
	}
	firstSession := len(lines)
	for i, session := range page.Sessions[:count] {
		label := truncatePlain(singleLine(session), listWidth-7)
		gap := strings.Repeat(" ", listWidth-6-visibleWidth(label))
		addList("   " + paint(palette.Info, "󰍜") + " " + paint(foreground, label+gap+string(welcomeSessionKeys[i])))
	}

	rows = make([]string, height)
	top := max(0, (height-len(lines))/2-2)
	copy(rows[top:], lines)
	if selected >= 0 && selected < count {
		cursorRow, cursorColumn = top+firstSession+selected+1, len(left)+6
	}
	return rows, count, cursorRow, cursorColumn
}
