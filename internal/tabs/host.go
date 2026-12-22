// Package tabs owns terminal input and output while multiplexing child PTYs.
// Run must not share its terminal reader with another interactive editor.
package tabs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/kkp"
	"github.com/iamcheyan/hoshi/internal/tabstate"
	"github.com/iamcheyan/hoshi/internal/theme"
	"github.com/rivo/uniseg"
	"golang.org/x/term"
)

// Controller owns session lifecycle and persistence. Every method is called on
// the Run goroutine. Resize receives child content dimensions, excluding chrome.
type Controller interface {
	Views() ([]View, string)
	Action(action, id string)
	Resize(w, h int)
	// Tick processes lifecycle events after the initial Resize and approximately
	// every 40 ms. True requests Run to return nil. False continues running,
	// regardless of whether any state changed.
	Tick() bool
}

// ListRequester optionally exposes a pending child command to open the tab list.
// TakeList runs after each Tick that returns false and should consume the request.
// True opens the list and focuses the active tab.
type ListRequester interface {
	TakeList() bool
}

// TabBarModeProvider optionally controls whether the host reserves a row for its tab bar.
type TabBarModeProvider interface {
	TabBarMode() string
}

// CloseRequester forwards a child-originated close request to the host.
type CloseRequester interface {
	TakeClose() string
}

type View struct {
	ID, Name, Icon, Status, Message string
	Open, Fork                      bool
	Session                         *Session
}

const (
	bracketedPasteStart = "\x1b[200~"
	bracketedPasteEnd   = "\x1b[201~"
)

type host struct {
	keyboard                      *kkp.Session
	controller                    Controller
	width, height                 int
	chrome                        int
	contentWidth, contentHeight   int
	views                         []View
	active                        string
	list                          bool
	closeID                       string
	closeIndex                    int
	listIndex, listOffset, scroll int
	messageKey                    string
	pending                       []byte
	reportDeadline                time.Time
	deferredEsc                   bool
	paste                         bool
	pasteSession                  *Session
	mouseSession                  *Session
	mouseButtons                  uint8
	rows                          []string
	cursor                        string
	hits                          []tabHit
	closeHits                     []tabHit
	hovered                       string
}
type tabHit struct {
	start, end int
	id         string
}

// Run hosts child sessions until the controller quits, input closes, or ctx is
// canceled. The caller retains ownership of the files and child sessions.
func Run(ctx context.Context, in, out *os.File, controller Controller) (err error) {
	if in == nil || out == nil || controller == nil {
		return errors.New("tabs: terminal and controller are required")
	}
	restore, err := enterTerminal(in, out)
	if err != nil {
		return err
	}
	defer restore(&err)
	inputs, stop, err := readTerminalInput(in)
	if err != nil {
		return err
	}
	defer stop()
	h := &host{controller: controller, keyboard: kkp.Detect(in, out)}
	h.keyboard.Start()
	defer h.keyboard.Stop()
	updateSize := func() (bool, error) {
		w, ht, e := term.GetSize(int(out.Fd()))
		if e != nil {
			return false, e
		}
		w, ht = max(1, w), max(1, ht)
		if w != h.width || ht != h.height {
			h.width, h.height = w, ht
			h.rows = nil
			return true, nil
		}
		return false, nil
	}
	wake := make(chan struct{}, 1)
	var visible *Session
	defer func() {
		if visible != nil {
			visible.watchRender(nil)
		}
	}()
	refresh := func() error {
		h.views, h.active = controller.Views()
		h.refreshLayout()
		var current *Session
		if v := h.selected(); v != nil {
			current = v.Session
		}
		if current != visible {
			if visible != nil {
				visible.watchRender(nil)
			}
			visible = current
			if visible != nil {
				visible.watchRender(wake)
			}
		}
		return h.draw(out)
	}
	if _, err = updateSize(); err != nil {
		return err
	}
	h.views, h.active = controller.Views()
	h.refreshLayout()
	if h.tick() {
		return nil
	}
	if err = refresh(); err != nil {
		return err
	}
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	// Only incomplete keys need a deadline. Don't round Esc up to a screen tick.
	keyDeadline := time.NewTimer(time.Hour)
	keyDeadline.Stop()
	defer keyDeadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
			if err = h.draw(out); err != nil {
				return err
			}
		case event := <-inputs:
			if resized, e := updateSize(); e != nil {
				return e
			} else if resized {
				h.views, h.active = controller.Views()
				h.refreshLayout()
				if h.chrome > 0 {
					h.bar()
				}
				h.clampListOffset()
			}
			if len(event.data) > 0 {
				h.pending = append(h.pending, event.data...)
				h.consume(false)
				if len(h.pending) != 0 {
					keyDeadline.Reset(40 * time.Millisecond)
				} else {
					keyDeadline.Stop()
				}
			}
			if event.err != nil {
				if errors.Is(event.err, io.EOF) {
					return nil
				}
				return event.err
			}
			if err = refresh(); err != nil {
				return err
			}
		case <-keyDeadline.C:
			h.consume(true)
			if !h.reportDeadline.IsZero() {
				keyDeadline.Reset(time.Until(h.reportDeadline))
			}
			if err = refresh(); err != nil {
				return err
			}
		case <-ticker.C:
			if _, err = updateSize(); err != nil {
				return err
			}
			if h.tick() {
				return nil
			}
			if err = refresh(); err != nil {
				return err
			}
		}
	}
}

func enterTerminal(in, out *os.File) (func(*error), error) {
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return nil, fmt.Errorf("tabs: raw terminal: %w", err)
	}
	// Save cursor on the primary screen. Disable wrapping during absolute-position
	// painting so a full-width bottom row never scrolls the physical terminal.
	if _, err := io.WriteString(out, "\x1b7\x1b[?1049h\x1b[?7l\x1b[?25l\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1004h\x1b[?1006h\x1b[?2004h"); err != nil {
		_ = term.Restore(int(in.Fd()), state)
		return nil, err
	}
	return func(result *error) {
		_, writeErr := io.WriteString(out, "\x1b[0m\x1b[?2004l\x1b[?1006l\x1b[?1004l\x1b[?1003l\x1b[?1002l\x1b[?1000l\x1b[?7h\x1b[0 q\x1b[?25h\x1b[?1049l\x1b8")
		restoreErr := term.Restore(int(in.Fd()), state)
		if *result == nil {
			*result = errors.Join(writeErr, restoreErr)
		}
	}, nil
}

func (h *host) chromeRows() int {
	mode := "show"
	if p, ok := h.controller.(TabBarModeProvider); ok {
		if configured := p.TabBarMode(); configured != "" {
			mode = configured
		}
	}
	open := 0
	for _, v := range h.views {
		if v.Open {
			open++
		}
	}
	switch mode {
	case "hide":
		return 0
	case "show":
		return 1
	default:
		if open > 1 {
			return 1
		}
		return 0
	}
}

func (h *host) refreshLayout() {
	chrome := h.chromeRows()
	contentWidth := max(1, h.width)
	contentHeight := max(1, h.height-chrome)
	if chrome == h.chrome && contentWidth == h.contentWidth && contentHeight == h.contentHeight {
		return
	}
	h.chrome = chrome
	h.contentWidth, h.contentHeight = contentWidth, contentHeight
	h.rows = nil
	h.controller.Resize(contentWidth, contentHeight)
}

func (h *host) tick() bool {
	if h.controller.Tick() {
		return true
	}
	h.views, h.active = h.controller.Views()
	h.refreshLayout()
	if c, ok := h.controller.(CloseRequester); ok {
		if id := c.TakeClose(); id != "" {
			h.views, h.active = h.controller.Views()
			h.refreshLayout()
			if h.chrome > 0 {
				h.bar()
			}
			h.requestClose(id)
		}
	}
	if c, ok := h.controller.(ListRequester); ok && c.TakeList() {
		h.views, h.active = h.controller.Views()
		h.openList()
	}
	return false
}

func (h *host) openList() {
	h.list = true
	h.listIndex = 0
	for i, v := range h.views {
		if v.ID == h.active {
			h.listIndex = i
			break
		}
	}
	h.clampListOffset()
}

func (h *host) selected() *View {
	for i := range h.views {
		if h.views[i].ID == h.active && h.views[i].Open {
			return &h.views[i]
		}
	}
	return nil
}
func (h *host) send(b []byte) {
	if v := h.selected(); v != nil && v.Session != nil {
		_ = v.Session.WriteInput(b)
	}
}

func (h *host) requestClose(id string) {
	for _, v := range h.views {
		if v.ID != id || !v.Open {
			continue
		}
		if v.Status == "running" || v.Status == "waiting" || v.Status == "initializing" {
			h.list = false
			h.closeID, h.closeIndex = id, 2
		} else {
			h.controller.Action("close", id)
			h.views, h.active = h.controller.Views()
			if h.width > 0 {
				h.bar()
			}
		}
		return
	}
}

func (h *host) action(action, id string) {
	if action == "close" {
		h.requestClose(id)
		return
	}
	h.controller.Action(action, id)
	h.views, h.active = h.controller.Views()
	h.refreshLayout()
	if h.chrome > 0 {
		h.bar()
	}
}

// consume retains incomplete escape sequences across reads. Paste payload is
// opaque, including host shortcuts, and remains pinned to its original child.
func (h *host) consume(flush bool) {
	for len(h.pending) > 0 {
		if h.paste {
			end := []byte(bracketedPasteEnd)
			n := bytes.Index(h.pending, end)
			found := n >= 0
			if found {
				n += len(end)
			} else {
				n = len(h.pending)
				for k := 1; k < len(end) && k <= len(h.pending); k++ {
					if bytes.Equal(h.pending[len(h.pending)-k:], end[:k]) {
						n = len(h.pending) - k
					}
				}
			}
			if n == 0 {
				return
			}
			if h.pasteSession != nil {
				_ = h.pasteSession.WriteInput(h.pending[:n])
			}
			h.pending = h.pending[n:]
			if found {
				h.paste = false
				h.pasteSession = nil
			}
			continue
		}
		// Preserve a possible report across the normal 40ms key flush. Re-arm
		// only for new bytes, never just because the timer fired.
		size, wait := h.keyboard.Probe(h.pending)
		// With confirmed KKP, Esc is encoded. A bare ESC or CSI may start
		// a paste (or another encoded key), not a standalone Esc to replay.
		// Keep legacy Esc timing outside this mode.
		pastePrefix := h.keyboard != nil && len(h.pending) < len(bracketedPasteStart) &&
			bytes.HasPrefix([]byte(bracketedPasteStart), h.pending)
		encodedPrefix := pastePrefix && len(h.pending) <= 2 && h.keyboard.Active()
		if encodedPrefix || (pastePrefix && len(h.pending) >= 3) {
			wait = 320 * time.Millisecond
		}
		if wait > 0 {
			if !flush || h.reportDeadline.IsZero() {
				h.reportDeadline = time.Now().Add(wait)
			}
			if time.Now().Before(h.reportDeadline) {
				if flush && !encodedPrefix {
					h.deferredEsc = true
				}
				return
			}
		}
		replay := h.deferredEsc || wait > 0
		if size == 0 && bytes.HasPrefix(h.pending, []byte("\x1b[?")) {
			// A non-CSI key (notably Enter) can terminate a tentative prefix.
			// Replay rather than treating that key as another CSI parameter.
			_, active := h.keyboard.Probe(h.pending[:1])
			replay = replay || active > 0
		}
		h.reportDeadline = time.Time{}
		h.deferredEsc = false
		if size > 0 {
			h.keyboard.Translate(string(h.pending[:size]))
			h.pending = h.pending[size:]
			continue
		}
		// A split paste opener still belongs to the CSI parser. Do not
		// expose its payload to keyboard report detection.
		if replay && !bytes.HasPrefix(h.pending, []byte("\x1b[2")) {
			// The old Esc deadline passed. Never combine it with a later shortcut.
			h.handle(h.pending[:1])
			h.pending = h.pending[1:]
			flush = false
			continue
		}
		n := 1
		if h.pending[0] >= utf8.RuneSelf {
			if !utf8.FullRune(h.pending) {
				return
			}
			_, n = utf8.DecodeRune(h.pending)
		} else if h.pending[0] == 0x1b {
			if len(h.pending) == 1 {
				if !flush {
					return
				}
			} else if h.pending[1] == 0x1b {
				// Keep a possible Meta arrow intact. If the second ESC is
				// followed by another key, the first ESC is standalone and
				// the second can begin a host shortcut.
				if len(h.pending) == 2 {
					if !flush {
						return
					}
					n = 1
				} else if h.keyboard != nil && bytes.HasPrefix(h.pending[1:], []byte("\x1b[?")) {
					n = 1
				} else if h.pending[2] == '[' || h.pending[2] == 'O' {
					n = 3
					for n < len(h.pending) {
						b := h.pending[n]
						n++
						if b >= 0x40 && b <= 0x7e {
							break
						}
					}
					if n == 3 || h.pending[n-1] < 0x40 || h.pending[n-1] > 0x7e {
						if !flush {
							return
						}
						n = len(h.pending)
					}
				} else {
					n = 1
				}
			} else if h.pending[1] == '[' || h.pending[1] == 'O' {
				n = 2
				for n < len(h.pending) {
					b := h.pending[n]
					n++
					if b >= 0x40 && b <= 0x7e {
						break
					}
				}
				if n == 2 || h.pending[n-1] < 0x40 || h.pending[n-1] > 0x7e {
					if !flush {
						return
					}
					n = len(h.pending)
				}
			} else {
				n = 2
			}
		}
		seq := h.pending[:n]
		h.pending = h.pending[n:]
		if string(seq) == bracketedPasteStart {
			h.paste = true
			h.pasteSession = nil
			if !h.list && h.closeID == "" {
				if v := h.selected(); v != nil && v.Message == "" {
					h.pasteSession = v.Session
				}
			}
			if h.pasteSession != nil {
				_ = h.pasteSession.WriteInput(seq)
			}
			continue
		}
		if h.keyboard != nil {
			translated := h.keyboard.Translate(string(seq))
			if translated == "" {
				continue
			}
			seq = []byte(translated)
		}
		h.handle(seq)
	}
}

func (h *host) handle(b []byte) {
	s := string(b)
	if h.closeID != "" {
		switch s {
		case "\x1b", "\x03":
			h.closeID = ""
		case "\x1b[A", "k":
			h.closeIndex = (h.closeIndex + 2) % 3
		case "\x1b[B", "j":
			h.closeIndex = (h.closeIndex + 1) % 3
		case "1", "2", "3":
			h.closeIndex = int(s[0] - '1')
			fallthrough
		case "\r", "\n":
			id, choice := h.closeID, h.closeIndex
			h.closeID = ""
			switch choice {
			case 0:
				h.controller.Action("close", id)
			case 1:
				h.controller.Action("close-stop", id)
			}
			h.views, h.active = h.controller.Views()
		}
		return
	}
	if s == "\x1b[I" || s == "\x1b[O" {
		h.send(b)
		return
	}
	// Interrupts always reach the child, including while an overlay is visible.
	if bytes.ContainsRune(b, 3) {
		h.send(b)
		return
	}
	shortcuts := map[string]string{"\x1bn": "new", "\x1bf": "fork", "\x1bw": "close", "\x1bd": "diff", "\x1bq": "quit", "\x1bs": "stop", "\x1br": "retry"}
	if a := shortcuts[s]; a != "" {
		h.list = false
		h.action(a, h.active)
		return
	}
	switch s {
	case "\x1bt":
		h.toggleList()
		return
	case "\x1b[1;3C", "\x1b\x1b[C":
		h.list = false
		h.switchTab(1)
		return
	case "\x1b[1;3D", "\x1b\x1b[D":
		h.list = false
		h.switchTab(-1)
		return
	}
	if strings.HasPrefix(s, "\x1b[<") && (strings.HasSuffix(s, "M") || strings.HasSuffix(s, "m")) {
		parts := strings.Split(s[3:len(s)-1], ";")
		if len(parts) == 3 {
			button, e1 := strconv.Atoi(parts[0])
			x, e2 := strconv.Atoi(parts[1])
			y, e3 := strconv.Atoi(parts[2])
			if e1 == nil && e2 == nil && e3 == nil && x >= 1 && x <= h.width && y >= 1 && y <= h.height {
				// A gesture that began in the child remains owned by that child,
				// even over the chrome or after a tab/overlay change.
				if h.mouseButtons != 0 && (button&32 != 0 || s[len(s)-1] == 'm') && button&64 == 0 {
					if h.mouseSession != nil {
						_ = h.mouseSession.WriteInput([]byte(fmt.Sprintf("\x1b[<%d;%d;%d%c", button, x, max(1, y-h.chrome), s[len(s)-1])))
					}
					if s[len(s)-1] == 'm' {
						h.mouseButtons &^= 1 << uint(button&3)
						if h.mouseButtons == 0 {
							h.mouseSession = nil
						}
					}
					return
				}
				if button&32 != 0 {
					if h.chrome > 0 && y == h.chrome {
						h.hovered = ""
						for _, hit := range h.hits {
							if x > hit.start && x <= hit.end {
								h.hovered = hit.id
								break
							}
						}
					} else {
						h.hovered = ""
					}
					// Pure hover is a host-only event. Button-held motion continues
					// through the existing child forwarding path below the bar.
					if button&3 == 3 {
						return
					}
				}
				if h.chrome > 0 && y <= h.chrome {
					if s[len(s)-1] == 'M' && button == 0 {
						switch {
						case x > h.width-min(3, h.width):
							h.list = false
							h.action("new", h.active)
						case x <= min(3, max(0, h.width-3)):
							h.toggleList()
						default:
							for _, hit := range h.closeHits {
								if x > hit.start && x <= hit.end {
									h.list = false
									h.action("close", hit.id)
									return
								}
							}
							for _, hit := range h.hits {
								if x > hit.start && x <= hit.end {
									h.list = false
									h.action("select", hit.id)
									break
								}
							}
						}
					}
					return
				}
				if h.list {
					if button == 64 {
						h.listIndex = max(0, h.listIndex-1)
					}
					if button == 65 {
						h.listIndex = min(max(0, len(h.views)-1), h.listIndex+1)
					}
					if button == 0 && s[len(s)-1] == 'M' {
						i := h.listOffset + y - h.chrome - 1
						if i >= 0 && i < len(h.views) {
							h.action("select", h.views[i].ID)
							h.list = false
						}
					}
					return
				}
				if v := h.selected(); v != nil && v.Message != "" {
					if button == 64 {
						h.scroll = max(0, h.scroll-3)
					}
					if button == 65 {
						h.scroll += 3
					}
					return
				}
				if button&64 == 0 && button&32 == 0 && button&3 != 3 && s[len(s)-1] == 'M' {
					if v := h.selected(); v != nil && v.Session != nil {
						if h.mouseButtons == 0 {
							h.mouseSession = v.Session
						}
						h.mouseButtons |= 1 << uint(button&3)
					}
				}
				h.send([]byte(fmt.Sprintf("\x1b[<%d;%d;%d%c", button, x, y-h.chrome, s[len(s)-1])))
				return
			}
		}
		return
	}
	if h.list {
		switch s {
		case "\x1b":
			h.list = false
		case "\x1b[A", "\x1bOA", "k":
			h.listIndex = max(0, h.listIndex-1)
		case "\x1b[B", "\x1bOB", "j":
			h.listIndex = min(max(0, len(h.views)-1), h.listIndex+1)
		case "\r", "\n":
			if h.listIndex >= 0 && h.listIndex < len(h.views) {
				h.action("select", h.views[h.listIndex].ID)
				h.list = false
			}
		}
		return
	}
	if v := h.selected(); v != nil && v.Message != "" {
		switch s {
		case "\x1b":
			h.action("dismiss", h.active)
		case "\x1b[A", "\x1bOA", "k":
			h.scroll = max(0, h.scroll-1)
		case "\x1b[B", "\x1bOB", "j":
			h.scroll++
		case "\x1b[5~":
			h.scroll = max(0, h.scroll-max(1, h.height-h.chrome-1))
		case "\x1b[6~", " ":
			h.scroll += max(1, h.height-h.chrome-1)
		case "\x1b[H", "g":
			h.scroll = 0
		case "\x1b[F", "G":
			h.scroll = 1 << 30
		}
		return
	}
	if s == "\x1b" {
		if v := h.selected(); v != nil && v.Session != nil && v.Session.EncodeEscape {
			b = []byte("\x1b[27u")
		}
	}
	h.send(b)
}
func (h *host) clampListOffset() {
	h.listIndex = min(max(0, h.listIndex), max(0, len(h.views)-1))
	visible := max(1, h.height-h.chrome)
	maxOffset := max(0, len(h.views)-visible)
	h.listOffset = min(max(0, h.listOffset), maxOffset)
	h.listOffset = min(h.listOffset, h.listIndex)
	if h.listIndex >= h.listOffset+visible {
		h.listOffset = h.listIndex - visible + 1
	}
}
func (h *host) toggleList() {
	h.list = !h.list
	if !h.list {
		return
	}
	h.listIndex = 0
	for i, v := range h.views {
		if v.ID == h.active {
			h.listIndex = i
			break
		}
	}
	h.clampListOffset()
}
func (h *host) switchTab(delta int) {
	var open []string
	index := -1
	for _, v := range h.views {
		if v.Open {
			if v.ID == h.active {
				index = len(open)
			}
			open = append(open, v.ID)
		}
	}
	if len(open) == 0 {
		return
	}
	if index < 0 {
		if delta < 0 {
			h.action("select", open[len(open)-1])
		} else {
			h.action("select", open[0])
		}
		return
	}
	h.action("select", open[(index+delta+len(open))%len(open)])
}

func paint(role, text string) string {
	if role == "" {
		return text
	}
	return "\x1b[" + role + "m" + text + "\x1b[0m"
}
func plain(s string) string {
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s)
}
func statusRole(status string, t theme.Theme) string {
	switch strings.ToLower(status) {
	case "error", "failed":
		return t.Error
	case "running", "starting", "working", "stopping", "busy":
		return t.Warning
	case "done", "completed", "ready", "idle":
		return t.Success
	}
	return t.Muted
}

// Alternate graphemes from each end, matching Neovim's 21-cell name budget
// without splitting combining sequences or double-width characters.
func middleTabName(name string, limit int) string {
	if ansi.StringWidth(name) <= limit {
		return name
	}
	if limit < 3 {
		return ansi.Truncate(name, limit, "")
	}
	var clusters []string
	g := uniseg.NewGraphemes(name)
	for g.Next() {
		clusters = append(clusters, g.Str())
	}
	left, right, used := 0, len(clusters)-1, 0
	leftTurn := true
	for left <= right {
		i := right
		if leftTurn {
			i = left
		}
		w := ansi.StringWidth(clusters[i])
		if used+w > limit-3 {
			break
		}
		used += w
		if leftTurn {
			left++
		} else {
			right--
		}
		leftTurn = !leftTurn
	}
	return strings.Join(clusters[:left], "") + "..." + strings.Join(clusters[right+1:], "")
}

func (h *host) bar() string {
	t := theme.Current()
	width := h.width
	h.hits, h.closeHits = nil, nil
	// Transparent surfaces inherit the document, not the terminal's reset black.
	surface := func(fg, bg string) string {
		if fg == "" {
			fg = "39"
		}
		if bg == "" {
			bg = t.Background
		}
		if bg == "" {
			bg = "49"
		}
		return "0;" + fg + ";" + bg
	}
	control := surface(t.TabControlFG, t.TabControlBG)
	fill := surface(t.TabFillFG, t.TabFillBG)
	right := " + "
	if width < 3 {
		right = strings.Repeat(" ", max(0, width-1)) + "+"
	}
	prefix := ansi.Truncate(" 󰍜 ", max(0, width-ansi.StringWidth(right)), "")
	used := ansi.StringWidth(prefix)
	available := width - used - ansi.StringWidth(right)
	var open []View
	active := 0
	for _, v := range h.views {
		if v.Open {
			if v.ID == h.active {
				active = len(open)
			}
			open = append(open, v)
		}
	}
	// Start with the active tab and retain as many preceding tabs as fit.
	start := active
	label := func(v View) string {
		text := plain(v.Name)
		if text == "" {
			text = plain(v.ID)
		}
		return middleTabName(text, 21)
	}
	hoverClose := false
	closeVisible := func(v View) bool {
		return v.ID == h.active || (hoverClose && v.ID == h.hovered)
	}
	tabPrefix := func(v View) string {
		if glyph := tabstate.IconGlyph(v.Icon); glyph != "" {
			if v.Fork {
				return " " + glyph + " fork "
			}
			return " " + glyph + " "
		}
		if v.Fork {
			return " 󰘬 fork "
		}
		return " 󰈙 "
	}
	tabFixed := func(v View) int {
		fixed := ansi.StringWidth(tabPrefix(v)) + 3
		if closeVisible(v) {
			fixed += 2
		}
		return fixed
	}
	total := 0
	if len(open) > 0 {
		total = ansi.StringWidth(label(open[active])) + tabFixed(open[active])
	}
	for start > 0 && total+ansi.StringWidth(label(open[start-1]))+tabFixed(open[start-1]) <= available {
		start--
		total += ansi.StringWidth(label(open[start])) + tabFixed(open[start])
	}
	// Choose the visible set without hover. Reveal the extra close only from
	// spare fill cells, never by evicting a tab or moving its close under the mouse.
	total = 0
	for _, v := range open[start:] {
		total += ansi.StringWidth(label(v)) + tabFixed(v)
	}
	hoverClose = available-total >= 2
	var b strings.Builder
	b.WriteString(paint(control, prefix))
	for i := start; i < len(open) && available > 0; i++ {
		v := open[i]
		fixed := tabFixed(v)
		name := middleTabName(label(v), min(21, max(0, available-fixed)))
		text := tabPrefix(v) + name + "  "
		if closeVisible(v) {
			text += " "
		}
		text += " "
		text = ansi.Truncate(text, available, "")
		w := ansi.StringWidth(text)
		role := surface(t.TabInactiveFG, t.TabInactiveBG)
		if v.ID == h.active {
			role = surface(t.TabActiveFG, t.TabActiveBG)
		}
		b.WriteString(paint(role, text))
		if closeVisible(v) && w >= 8 && strings.HasSuffix(text, "  ") {
			h.closeHits = append(h.closeHits, tabHit{used + w - 3, used + w - 2, v.ID})
		}
		h.hits = append(h.hits, tabHit{used, used + w, v.ID})
		used += w
		available -= w
	}
	b.WriteString(paint(fill, strings.Repeat(" ", max(0, width-used-ansi.StringWidth(right)))))
	b.WriteString(paint(control, right))
	return b.String()
}

func (h *host) draw(out io.Writer) error {
	h.refreshLayout()
	// Consume clipboard requests once, including those from hidden children.
	// Only the currently selected child's request reaches the physical terminal.
	for _, v := range h.views {
		if v.Session != nil {
			clipboard := v.Session.takeClipboard()
			if v.ID == h.active && v.Open && len(clipboard) > 0 {
				if _, err := out.Write(clipboard); err != nil {
					return err
				}
			}
		}
	}
	rows := make([]string, h.height)
	if h.chrome > 0 {
		rows[0] = h.bar()
	} else {
		h.hits, h.closeHits = nil, nil
	}
	start := h.chrome
	bodyHeight := max(1, h.height-start)
	cursor := "\x1b[?25l"
	t := theme.Current()
	v := h.selected()
	var message, status, key string
	if v != nil && v.Message != "" {
		message, status, key = v.Message, v.Status, v.ID+"\x00"+v.Message
	}
	switch {
	case h.closeID != "":
		lines := []string{"Close running tab:", "1. Continue in background", "2. Stop and close", "3. Cancel"}
		for y := start; y < h.height && y-start < len(lines); y++ {
			line := y - start
			role := t.Muted
			if line > 0 && line-1 == h.closeIndex {
				role = t.MenuSelectedFG + ";" + t.MenuSelectedBG
			}
			rows[y] = paint(role, ansi.Truncate(lines[line], h.width, "…"))
		}
	case h.list:
		h.clampListOffset()
		for y := start; y < h.height && h.listOffset+y-start < len(h.views); y++ {
			i := h.listOffset + y - start
			item := h.views[i]
			state := "closed"
			if item.Open {
				state = "open"
			}
			text := fmt.Sprintf(" %s [%s] %s", plain(item.Name), state, plain(item.Status))
			role := statusRole(item.Status, t)
			if i == h.listIndex {
				role = t.MenuSelectedFG + ";" + t.MenuSelectedBG
			}
			rows[y] = paint(role, ansi.Truncate(text, h.width, "…"))
		}
	case message != "":
		if key != h.messageKey {
			h.messageKey = key
			h.scroll = 0
		}
		var lines []string
		for _, line := range strings.Split(strings.ReplaceAll(message, "\r\n", "\n"), "\n") {
			line = plain(line)
			if line == "" {
				lines = append(lines, "")
				continue
			}
			for ansi.StringWidth(line) > h.width {
				piece := ansi.Truncate(line, h.width, "")
				if piece == "" {
					lines = append(lines, " ")
					line = string([]rune(line)[1:])
					continue
				}
				lines = append(lines, piece)
				line = strings.TrimPrefix(line, piece)
			}
			lines = append(lines, line)
		}
		h.scroll = min(max(0, h.scroll), max(0, len(lines)-bodyHeight))
		for y := start; y < h.height && h.scroll+y-start < len(lines); y++ {
			line := lines[h.scroll+y-start]
			role := statusRole(status, t)
			if strings.HasPrefix(line, "+") {
				role = t.DiffAdded
			}
			if strings.HasPrefix(line, "-") {
				role = t.DiffRemoved
			}
			rows[y] = paint(role, line)
		}
	case v != nil && v.Session != nil:
		body := strings.Split(strings.ReplaceAll(v.Session.render(), "\r\n", "\n"), "\n")
		for y := start; y < h.height && y-start < len(body); y++ {
			rows[y] = ansi.Truncate(body[y-start], h.width, "")
		}
		screen := v.Session.Screen
		pos := screen.CursorPosition()
		if !screen.CursorHidden() && pos.Y < bodyHeight {
			style, blink := screen.CursorStyle()
			shape := int(style)*2 + 1
			if !blink {
				shape++
			}
			cursor = fmt.Sprintf("\x1b[%d;%dH\x1b[%d q\x1b[?25h", max(0, pos.Y)+start+1, min(h.width, max(0, pos.X)+1), shape)
		}
	default:
		if start < h.height {
			rows[start] = paint(t.Muted, ansi.Truncate("Alt+n new tab · Alt+t tab list", h.width, "…"))
		}
	}
	var b strings.Builder
	changed := false
	for y, row := range rows {
		if y >= len(h.rows) || h.rows[y] != row {
			if !changed {
				b.WriteString("\x1b[?25l")
				changed = true
			}
			fmt.Fprintf(&b, "\x1b[%d;1H\x1b[0m\x1b[2K%s\x1b[0m", y+1, row)
		}
	}
	if changed || cursor != h.cursor {
		b.WriteString(cursor)
	}
	if b.Len() == 0 {
		return nil
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return err
	}
	h.rows = rows
	h.cursor = cursor
	return nil
}
