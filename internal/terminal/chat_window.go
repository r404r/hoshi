package terminal

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
	"github.com/rivo/uniseg"
)

// ChatWindow owns the document, live reply and viewport independently of the
// terminal cursor. Only Paint writes terminal controls; document writes never do.
type ChatWindow struct {
	Title                                                      func(int) string
	StatusText                                                 func(remainingRows int) string
	ToolGroupLabel                                             func(names []string, failed, stopped int) string
	FocusedToolLabel                                           func(calls []ActivityCall) string
	AnimateTools                                               bool
	Color                                                      bool
	ShowScrollbar                                              bool
	RelativeLineNumbers                                        func() bool
	ScreenHeight                                               func() int
	CornerBadges                                               func() []CornerBadge
	mu                                                         sync.Mutex
	out                                                        io.Writer
	region                                                     func() (int, int, int)
	entries                                                    []chatEntry
	toolCards                                                  map[string]*ToolCard
	activeToolGroup                                            *toolGroup
	toolsExpanded                                              bool
	focusedTools                                               bool
	pendingScrollLines                                         int
	pendingScrollTimer                                         *time.Timer
	pendingScrollEpoch                                         uint64
	partial                                                    string
	pending                                                    string
	approvalNotice                                             []string
	inlineSelection                                            []string
	live                                                       []string
	liveRender                                                 func(width int) []string
	liveWidth                                                  int
	liveTheme                                                  string
	offset                                                     int
	reading                                                    bool
	paintHolds                                                 int
	cursorWidth, cursorRow, cursorColumn                       int
	previous                                                   []string
	lastTop, lastWidth                                         int
	selecting                                                  bool
	selectionViewport                                          []string
	selectionRow1, selectionCol1, selectionRow2, selectionCol2 int
}

type chatEntry struct {
	activity *Activity
	fold     *bool
	text     string
	render   func(width int) []string
	group    *toolGroup
	diff     *ToolCard
	status   bool
	user     bool

	// Committed text and its role are immutable. These caches are owned by v.mu.
	blankChecked, blankText   bool
	styledValid               bool
	promptColor, messageColor string
	styledText                string
	wrappedTheme              string
	wrapCache                 map[int][]string
}

func (e *chatEntry) isBlankText() bool {
	if e.render != nil {
		return false
	}
	if !e.blankChecked {
		e.blankText = strings.TrimSpace(ansi.Strip(e.text)) == ""
		e.blankChecked = true
	}
	return e.blankText
}

func (e *chatEntry) wrapped(width int) []string {
	if e.render != nil {
		themeKey := theme.Current().Name
		if e.wrappedTheme != themeKey {
			e.wrapCache = nil
			e.wrappedTheme = themeKey
		}
		if rows, ok := e.wrapCache[width]; ok {
			return rows
		}
		rows := e.render(width)
		e.cacheWrap(width, rows)
		return rows
	}
	text := e.text
	if e.user {
		pal := theme.Current()
		if !e.styledValid || e.promptColor != pal.Prompt || e.messageColor != pal.UserMessage {
			plain := ansi.Strip(text)
			prefix := ""
			if strings.HasPrefix(plain, PromptPrefix) {
				prefix = PromptPrefix
				if pal.Prompt != "" {
					prefix = "\x1b[" + pal.Prompt + "m" + prefix + "\x1b[0m"
				}
				plain = strings.TrimPrefix(plain, PromptPrefix)
			}
			if pal.UserMessage != "" {
				e.styledText = prefix + "\x1b[" + pal.UserMessage + "m" + plain + "\x1b[0m"
			} else {
				e.styledText = prefix + plain
			}
			e.styledValid = true
			e.promptColor, e.messageColor = pal.Prompt, pal.UserMessage
			e.wrapCache = nil
		}
		text = e.styledText
	}
	if rows, ok := e.wrapCache[width]; ok {
		return rows
	}
	rows := wrapTranscriptText(text, width)
	e.cacheWrap(width, rows)
	return rows
}

func (e *chatEntry) cacheWrap(width int, rows []string) {
	// Bound memory across resizes while retaining all normal gutter probes.
	if len(e.wrapCache) >= 8 {
		e.wrapCache = nil
	}
	if e.wrapCache == nil {
		e.wrapCache = make(map[int][]string)
	}
	e.wrapCache[width] = rows
}

type toolGroup struct {
	cards    []*ToolCard
	autoDiff *ToolCard
	expanded bool
	phase    int
}

// ToolCard is a live tool execution shown in the transcript. Full output stays
// available to the conversation; Expanded only controls its terminal preview.
type ToolCard struct {
	ID, Name, Title, Arguments, Output string
	PreviewLines                       int
	PreviewTail                        bool
	StartedAt                          time.Time
	Duration                           time.Duration
	Done, Failed, Stopped              bool
	diffAdded, diffRemoved             int
	diffOpen                           bool
}

func (v *ChatWindow) SelectScreenRange(active bool, row1, col1, row2, col2 int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	width, top, bottom := v.region()
	if width < 2 || bottom < top {
		return
	}
	if active && !v.selecting {
		v.selectionViewport = append([]string(nil), v.previous...)
	}
	v.selecting = active
	v.selectionRow1, v.selectionCol1 = row1-(top-1), col1
	v.selectionRow2, v.selectionCol2 = row2-(top-1), col2
	_ = v.paintLocked()
}

func NewChatWindow(out io.Writer, region func() (int, int, int)) *ChatWindow {
	return &ChatWindow{out: out, region: region}
}

// ScreenRows returns exactly the visible text, including the live response.
func (v *ChatWindow) ScreenRows() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.previous...)
}

func (v *ChatWindow) Write(p []byte) (int, error) {
	return v.write(p, false)
}

// WriteUserMessage records explicitly identified user text for theme-aware rendering.
func (v *ChatWindow) WriteUserMessage(p []byte) (int, error) {
	return v.write(p, true)
}

func (v *ChatWindow) write(p []byte, user bool) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	// Output is data, not a cursor script. Retain SGR styling, discard other
	// control sequences; CR and erase-line implement transient progress lines.
	s := v.pending + string(p)
	v.pending = ""
	for len(s) > 0 {
		switch s[0] {
		case '\x1b':
			if len(s) > 1 && s[1] == ']' {
				end := strings.IndexByte(s, '\a')
				terminator := 1
				if st := strings.Index(s, "\x1b\\"); st >= 0 && (end < 0 || st < end) {
					end, terminator = st, 2
				}
				if end < 0 {
					v.pending = s
					s = ""
					continue
				}
				s = s[end+terminator:]
			} else if len(s) > 1 && s[1] == '[' {
				end := 2
				for end < len(s) && (s[end] < 0x40 || s[end] > 0x7e) {
					end++
				}
				if end == len(s) {
					v.pending = s
					s = ""
					continue
				}
				if s[end] == 'm' {
					v.partial += s[:end+1]
				}
				if s[end] == 'K' {
					v.partial = ""
				}
				s = s[end+1:]
			} else if len(s) > 1 {
				s = s[2:]
			} else {
				v.pending = s
				s = ""
			}
		case '\r':
			v.partial = ""
			s = s[1:]
		case '\n':
			line := v.partial
			v.entries = append(v.entries, chatEntry{text: line, user: user})
			v.partial = ""
			s = s[1:]
			if v.offset > 0 {
				contentWidth, _, _ := v.viewportChromeLocked()
				v.offset += len(wrapTranscriptText(line, contentWidth))
			}
		case '\a', '\b':
			s = s[1:]
		default:
			end := strings.IndexAny(s, "\x1b\r\n\a\b")
			if end < 0 {
				end = len(s)
			}
			v.partial += s[:end]
			s = s[end:]
		}
	}
	return len(p), v.paintLocked()
}

// WriteBlock records a dynamic document block that re-renders for the active
// viewport width and theme whenever the terminal resizes or enters transcript
// browsing. The callback must return rows already fitted within width.
func (v *ChatWindow) WriteBlock(render func(width int) []string) {
	if render == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.partial != "" {
		v.entries = append(v.entries, chatEntry{text: v.partial})
		v.partial = ""
	}
	v.entries = append(v.entries, chatEntry{render: render})
	if v.offset > 0 {
		contentWidth, _, _ := v.viewportChromeLocked()
		v.offset += len(v.entries[len(v.entries)-1].wrapped(contentWidth))
	}
	v.previous = nil
	_ = v.paintLocked()
}

// WriteStatus records an application notice as a distinct block, without
// inferring message type from visible text or terminal color.
func (v *ChatWindow) WriteStatus(text string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.partial != "" {
		v.entries = append(v.entries, chatEntry{text: v.partial})
		v.partial = ""
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		v.entries = append(v.entries, chatEntry{text: line, status: true})
	}
	if v.offset > 0 {
		contentWidth, _, _ := v.viewportChromeLocked()
		v.offset += len(wrapTranscriptText(text, contentWidth))
	}
	v.previous = nil
	_ = v.paintLocked()
}

// EnsureBlankLine separates subsequent output from the last document entry.
func (v *ChatWindow) EnsureBlankLine() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.partial == "" && len(v.entries) == 0 {
		return
	}
	if v.partial != "" && strings.TrimSpace(ansi.Strip(v.partial)) == "" {
		v.entries = append(v.entries, chatEntry{text: v.partial})
		v.partial = ""
		if v.offset > 0 {
			v.offset++
		}
		_ = v.paintLocked()
		return
	}
	if v.partial != "" {
		if v.offset > 0 {
			contentWidth, _, _ := v.viewportChromeLocked()
			v.offset += len(wrapTranscriptText(v.partial, contentWidth))
		}
		v.entries = append(v.entries, chatEntry{text: v.partial})
		v.partial = ""
	} else if len(v.entries) > 0 {
		last := v.entries[len(v.entries)-1]
		if last.activity == nil && last.group == nil && last.diff == nil && last.render == nil && strings.TrimSpace(ansi.Strip(last.text)) == "" {
			return
		}
	}
	v.entries = append(v.entries, chatEntry{})
	if v.offset > 0 {
		v.offset++
	}
	_ = v.paintLocked()
}

// toolAnchorLocked tracks the top visible entry across changes to tool heights.
// A folded-away row falls back to its header, not an unrelated later entry.
func (v *ChatWindow) toolAnchorLocked() func() {
	if v.offset == 0 {
		return func() {}
	}
	width, top, bottom := v.region()
	if width < 2 || bottom < top {
		return func() {}
	}
	height := bottom - top + 1
	contentWidth, _, _ := v.chromeLocked(width, height)
	var starts []int
	rows, _ := v.documentWithHeadersLocked(contentWidth, &starts)
	live := v.liveRowsLocked(contentWidth)
	start := max(0, len(rows)+len(live)-height-v.offset)
	index := sort.Search(len(starts), func(i int) bool { return starts[i] > start }) - 1
	return func() {
		var current []int
		updated, _ := v.documentWithHeadersLocked(contentWidth, &current)
		if index >= 0 {
			start += current[index] - starts[index]
			if index+1 < len(current) && start >= current[index+1] {
				start = current[index]
			}
		}
		v.offset = max(0, len(updated)+len(live)-height-start)
	}
}

// StartToolCard appends one live execution card in call order.
func (v *ChatWindow) StartToolCard(id, name, title, args string, previewLines int, previewTail bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	restore := v.toolAnchorLocked()
	if v.toolCards == nil {
		v.toolCards = make(map[string]*ToolCard)
	}
	if v.partial != "" {
		v.entries = append(v.entries, chatEntry{text: v.partial})
		v.partial = ""
	}
	if previewLines < 1 {
		previewLines = 10
	}
	if v.activeToolGroup == nil {
		v.activeToolGroup = &toolGroup{expanded: v.toolsExpanded}
		v.entries = append(v.entries, chatEntry{group: v.activeToolGroup})
	}
	card := &ToolCard{ID: id, Name: name, Title: title, Arguments: args, PreviewLines: previewLines, PreviewTail: previewTail, StartedAt: time.Now()}
	v.activeToolGroup.cards = append(v.activeToolGroup.cards, card)
	v.toolCards[id] = card
	restore()
	_ = v.paintLocked()
}

// EndToolTurn finalizes the summary at the user-turn boundary.
func (v *ChatWindow) EndToolTurn() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeToolGroup == nil {
		return
	}
	for _, card := range v.activeToolGroup.cards {
		if !card.Done {
			card.Done, card.Stopped = true, true
			card.Duration = time.Since(card.StartedAt)
		}
	}
	v.activeToolGroup = nil
	v.toolCards = nil
	_ = v.paintLocked()
}

// UpdateToolCard replaces a card's live preview or final result by call ID.
func (v *ChatWindow) UpdateToolCard(id, output string, duration time.Duration, failed, done bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	card := v.toolCards[id]
	if card == nil {
		return
	}
	restore := v.toolAnchorLocked()
	card.Output = ansi.Strip(output)
	card.Duration, card.Failed, card.Done = duration, failed, done
	if done && !failed && !card.Stopped && (card.Name == "edit" || card.Name == "write") && !card.hasDiff() {
		for line := range strings.SplitSeq(card.Output, "\n") {
			if strings.HasPrefix(line, "+") {
				card.diffAdded++
			} else if strings.HasPrefix(line, "-") {
				card.diffRemoved++
			}
		}
		if card.hasDiff() {
			group := v.activeToolGroup
			if group.autoDiff != nil {
				group.autoDiff.diffOpen = false
			}
			group.autoDiff = card
			card.diffOpen = true
			v.entries = append(v.entries, chatEntry{diff: card})
		}
	}
	restore()
	_ = v.paintLocked()
}

// SetToolsExpanded matches Pi's global app.tools.expand toggle.
func (v *ChatWindow) SetToolsExpanded(expanded bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.toolsExpanded = expanded
	v.setToolGroupsExpandedLocked(expanded)
	_ = v.paintLocked()
}

func (v *ChatWindow) ToggleToolsExpanded() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.toolsExpanded = !v.toolsExpanded
	v.setToolGroupsExpandedLocked(v.toolsExpanded)
	_ = v.paintLocked()
	return v.toolsExpanded
}

func (v *ChatWindow) setToolGroupsExpandedLocked(expanded bool) {
	defer v.toolAnchorLocked()()
	for _, entry := range v.entries {
		if entry.activity != nil {
			entry.activity.expand(expanded)
		}
		if entry.group == nil {
			continue
		}
		entry.group.expanded = expanded
	}
}

// ToggleToolGroupAtScreenRow toggles a group or diff header under the
// pointer. screenRow is zero-based, like terminal mouse coordinates.
func (v *ChatWindow) ToggleToolGroupAtScreenRow(screenRow int) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	width, top, bottom := v.region()
	if width < 2 || bottom < top {
		return false
	}
	viewportRow := screenRow - (top - 1)
	height := bottom - top + 1
	if viewportRow < 0 || viewportRow >= height {
		return false
	}
	if v.reading || v.selecting || v.lastWidth != width || v.lastTop != top || len(v.previous) != height {
		return false
	}
	contentWidth, _, _ := v.chromeLocked(width, height)
	return v.toggleToolLocked(viewportRow, contentWidth, height, true)
}

// ToggleToolAtDocumentRow toggles a group or diff header at a zero-based
// absolute row of Transcript(width), including while the browser owns painting.
func (v *ChatWindow) ToggleToolAtDocumentRow(row, width int) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if row < 0 || width < 2 {
		return false
	}
	_, top, bottom := v.region()
	return v.toggleToolLocked(row, width, max(1, bottom-top+1), false)
}

func (v *ChatWindow) toggleToolLocked(row, width, height int, relative bool) bool {
	document, headers := v.documentWithHeadersLocked(width, nil)
	live := v.liveRowsLocked(width)
	start := max(0, len(document)+len(live)-height-v.offset)
	if relative {
		row += start
	}
	entry := headers[row]
	switch {
	case entry.fold != nil:
		*entry.fold = !*entry.fold
	case entry.group != nil:
		entry.group.expanded = !entry.group.expanded
	case entry.diff != nil:
		entry.diff.diffOpen = !entry.diff.diffOpen
		if group := v.activeToolGroup; group != nil && group.autoDiff == entry.diff {
			group.autoDiff = nil
		}
	default:
		return false
	}
	// Anchor the painted frame, not wheel packets that haven't painted yet.
	v.pendingScrollLines = 0
	v.flushQueuedScrollLocked()
	updated := v.documentRowsLocked(width)
	if row < start {
		start = max(row, start+len(updated)-len(document))
	}
	v.offset = max(0, len(updated)+len(live)-height-start)
	_ = v.paintLocked()
	return true
}

// RefreshToolCards advances the highlight and refreshes running elapsed times.
func (v *ChatWindow) RefreshToolCards() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.reading && v.offset == 0 && !v.selecting {
		for i := len(v.entries) - 1; i >= 0; i-- {
			if x := v.entries[i].activity; x != nil && !x.Start.IsZero() {
				_ = v.paintLocked()
				return
			}
		}
	}
	group := v.activeToolGroup
	if group == nil || v.reading || v.selecting || v.offset > 0 || len(v.approvalNotice) > 0 {
		return
	}
	for _, card := range group.cards {
		if !card.Done && (v.AnimateTools || group.expanded) {
			group.phase++
			_ = v.paintLocked()
			return
		}
	}
}

func (v *ChatWindow) liveRowsLocked(width int) []string {
	if v.liveRender != nil {
		themeKey := theme.Current().Name
		if v.live == nil || v.liveWidth != width || v.liveTheme != themeKey {
			v.live = v.liveRender(width)
			v.liveWidth = width
			v.liveTheme = themeKey
		}
	}
	return v.live
}

func (v *ChatWindow) SetLive(rows []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.offset > 0 {
		contentWidth, _, _ := v.viewportChromeLocked()
		prev := len(v.liveRowsLocked(contentWidth))
		// While the user is looking at history, keep the same document rows
		// visible as the transient streamed reply grows or shrinks.
		v.offset = max(0, v.offset+len(rows)-prev)
	}
	v.liveRender = nil
	v.liveWidth = 0
	v.liveTheme = ""
	v.live = append([]string(nil), rows...)
	_ = v.paintLocked()
}

// SetLiveBlock sets a dynamic live streaming reply that re-renders for the
// active viewport or transcript content width without double-wrapping.
func (v *ChatWindow) SetLiveBlock(render func(width int) []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	prev := 0
	contentWidth := 0
	if v.offset > 0 {
		contentWidth, _, _ = v.viewportChromeLocked()
		prev = len(v.liveRowsLocked(contentWidth))
	}
	v.liveRender = render
	v.live = nil
	v.liveWidth = 0
	v.liveTheme = ""
	if v.offset > 0 {
		next := len(v.liveRowsLocked(contentWidth))
		v.offset = max(0, v.offset+next-prev)
	}
	_ = v.paintLocked()
}

// SetInlineSelection updates the current picker at the end of the transcript.
// Closing it commits the title and outcome as ordinary transcript rows.
func (v *ChatWindow) SetInlineSelection(rows []string, outcome string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.inlineSelection) == 0 && len(rows) == 0 && outcome == "" {
		return nil
	}
	v.inlineSelection = append(v.inlineSelection[:0], rows...)
	if outcome != "" {
		for _, line := range strings.Split(outcome, "\n") {
			v.entries = append(v.entries, chatEntry{text: line})
		}
	}
	v.offset = 0
	return v.paintLocked()
}

// SetApprovalNotice shows a temporary permission request as ordinary transcript
// rows. Clearing it leaves the transcript ready for a compact audit entry.
func (v *ChatWindow) SetApprovalNotice(label, prompt string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.approvalNotice = nil
	if label != "" || prompt != "" {
		for _, line := range strings.Split(strings.ReplaceAll(label, "\r", ""), "\n") {
			v.approvalNotice = append(v.approvalNotice, safeTopLine(line, 1<<20))
		}
		if prompt != "" {
			v.approvalNotice = append(v.approvalNotice, safeTopLine(prompt, 1<<20))
		}
		v.offset = 0
	}
	_ = v.paintLocked()
}

// ScrolledTop returns the document row at the top, including the live reply.
// A negative result means the user is following the latest output.
func (v *ChatWindow) ScrolledTop() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.offset == 0 {
		return -1
	}
	width, top, bottom := v.region()
	if width < 2 || bottom < top {
		return -1
	}
	height := bottom - top + 1
	contentWidth, _, _ := v.chromeLocked(width, height)
	return max(0, len(v.documentRowsLocked(contentWidth))+len(v.liveRowsLocked(contentWidth))-height-v.offset)
}

// BrowseStatus is placed in the footer's right-hand status slot while browsing history.
func (v *ChatWindow) BrowseStatus() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.reading || v.offset <= 0 {
		return ""
	}
	if v.StatusText != nil {
		return v.StatusText(v.offset)
	}
	return fmt.Sprintf("Browsing history · %d rows below · PgDn to latest", v.offset)
}

func (v *ChatWindow) Scroll(pages int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.flushQueuedScrollLocked()
	_, top, bottom := v.region()
	if pages == 0 {
		v.offset = 0
	} else {
		v.offset = max(0, v.offset+pages*max(1, bottom-top))
	}
	_ = v.paintLocked()
}

// ScrollLines moves only the transcript, leaving the input cursor untouched.
func (v *ChatWindow) BrowsePosition(width int) (firstRow, totalRows int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, top, bottom := v.region()
	if width < 2 || bottom < top {
		return 0, 0
	}
	height := bottom - top + 1
	totalRows = len(v.documentRowsLocked(width)) + len(v.liveRowsLocked(width))
	firstRow = max(0, totalRows-height-v.offset)
	return firstRow, totalRows
}

// SharedTranscript is a bounded, read-only projection. Unlike the terminal
// screen it contains no native composer, cursor, or interactive selector.
func (v *ChatWindow) SharedTranscript(width, limit int) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	rows, _ := v.documentWithOptionsLocked(width, nil, true, true)
	rows = append(rows, v.liveRowsLocked(width)...)
	start, size := len(rows), 0
	for start > 0 && size+len(rows[start-1])+1 <= limit {
		start--
		size += len(rows[start]) + 1
	}
	return strings.Join(rows[start:], "\n")
}

func (v *ChatWindow) Transcript(width int) string {
	return v.transcript(width, false)
}

// FocusedTranscript collapses tool activity into local, deterministic summaries
// without changing the stored entries or their expansion state.
func (v *ChatWindow) FocusedTranscript(width int) string {
	return v.transcript(width, true)
}

// ToggleFocusedTools switches the shared compact projection without changing tool expansion state.
func (v *ChatWindow) ToggleFocusedTools() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	restore := v.toolAnchorLocked()
	v.focusedTools = !v.focusedTools
	restore()
	v.cursorWidth = 0
	v.previous = nil
	_ = v.paintLocked()
	return v.focusedTools
}

func (v *ChatWindow) FocusedTools() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.focusedTools
}

func (v *ChatWindow) transcript(width int, focused bool) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	rows, _ := v.documentWithOptionsLocked(width, nil, focused || v.focusedTools)
	if n := len(v.inlineSelection); n > 0 && n <= len(rows) {
		rows = rows[:len(rows)-n]
	}
	return strings.Join(append(rows, v.liveRowsLocked(width)...), "\n")
}

// TranscriptCursor is the last document position, independent of the draft.
func (v *ChatWindow) TranscriptCursor(width int) (row, column int, ok bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cursorRow, v.cursorColumn, width > 0 && width == v.cursorWidth
}

func (v *ChatWindow) SaveTranscriptCursor(width, row, column int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.cursorWidth, v.cursorRow, v.cursorColumn = width, row, column
}

func (v *ChatWindow) SetTranscriptTop(row, width int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.flushQueuedScrollLocked()
	_, top, bottom := v.region()
	height := max(1, bottom-top+1)
	contentWidth, _, _ := v.chromeLocked(width, height)
	total := len(v.documentRowsLocked(contentWidth)) + len(v.liveRowsLocked(contentWidth))
	if row < 0 {
		v.offset = 0
	} else {
		v.offset = max(0, total-height-row)
	}
	v.previous = nil
	if !v.reading {
		_ = v.paintLocked()
	}
}

// SetScrollbarVisible updates transcript chrome safely while rendering.
func (v *ChatWindow) SetScrollbarVisible(visible bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ShowScrollbar == visible {
		return
	}
	v.ShowScrollbar = visible
	// Force a full repaint so a stale scrollbar column is not left behind and
	// the transcript is rewrapped to the new content width immediately.
	v.previous = nil
	if !v.reading {
		_ = v.paintLocked()
	}
}

func (v *ChatWindow) SetReading(reading bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.reading == reading {
		return
	}
	v.flushQueuedScrollLocked()
	v.reading = reading
	if !reading {
		v.previous = nil
		_ = v.paintLocked()
	}
}

func (v *ChatWindow) DocumentRowAtViewportPosition(position int, width int) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if width < 2 {
		return 0
	}
	rows := v.documentRowsLocked(width)
	_, top, bottom := v.region()
	height := max(1, bottom-top+1)
	total := len(rows) + len(v.liveRowsLocked(width))
	start := max(0, total-height-v.offset)
	return min(max(0, start+position), max(0, total-1))
}

// wrapTranscriptText keeps user prompt continuations aligned under the prompt.
// Wrap at render time so resizing never alters the recorded message.
func wrapTranscriptText(line string, width int) []string {
	plain := ansi.Strip(line)
	if width < 5 || (!strings.HasPrefix(plain, PromptPrefix) && !strings.HasPrefix(plain, ChatIndent) && !strings.HasPrefix(plain, " ") && !strings.HasPrefix(plain, "✦ ")) {
		return transcriptRows(line, max(1, width-1))
	}
	prefix := ansi.Cut(line, 0, 2)
	body := ansi.Cut(line, 2, ansi.StringWidth(line))
	parts := transcriptRows(body, width-3)
	for i := range parts {
		if i == 0 {
			parts[i] = prefix + parts[i]
		} else {
			parts[i] = ChatIndent + parts[i]
		}
	}
	return parts
}

func (v *ChatWindow) documentRowsLocked(width int) []string {
	rows, _ := v.documentWithHeadersLocked(width, nil)
	return rows
}

func (v *ChatWindow) documentWithHeadersLocked(width int, starts *[]int) ([]string, map[int]chatEntry) {
	return v.documentWithOptionsLocked(width, starts, v.focusedTools)
}

func (v *ChatWindow) documentWithOptionsLocked(width int, starts *[]int, focused bool, omitControls ...bool) ([]string, map[int]chatEntry) {
	var rows []string
	headers := make(map[int]chatEntry)
	if v.Title != nil {
		if title := v.Title(width); strings.TrimSpace(ansi.Strip(title)) != "" {
			rows = append(rows, title, "")
		}
	}
	previousActivity := false
	previousStatus := false
	conversationStarted := false
	collapsed := false
	summaryRow, summaryHeight := -1, 0
	var calls []ActivityCall
	updateSummary := func() {
		if summaryRow < 0 {
			return
		}
		label := focusedToolSummary(calls)
		if v.FocusedToolLabel != nil {
			label = v.FocusedToolLabel(calls)
		}
		marker := focusedToolMarker(calls)
		line := marker + " " + singleLine(label)
		if v.AnimateTools {
			pal := theme.Current()
			color := pal.Muted
			switch marker {
			case "✓":
				color = pal.Success
			case "✗":
				color = pal.Error
			case "✓✗":
				line = "\x1b[" + pal.Success + "m✓\x1b[0m\x1b[" + pal.Error + "m✗\x1b[0m \x1b[" + pal.Muted + "m" + singleLine(label) + "\x1b[0m"
				wrapped := wrapTranscriptText("  "+line, width)
				rows = append(rows[:summaryRow], append(wrapped, rows[summaryRow+summaryHeight:]...)...)
				summaryHeight = len(wrapped)
				return
			}
			line = "\x1b[" + color + "m" + marker + "\x1b[0m \x1b[" + pal.Muted + "m" + singleLine(label) + "\x1b[0m"
		}
		wrapped := wrapTranscriptText("  "+line, width)
		rows = append(rows[:summaryRow], append(wrapped, rows[summaryRow+summaryHeight:]...)...)
		summaryHeight = len(wrapped)
	}
	for i := range v.entries {
		entry := &v.entries[i]
		if starts != nil {
			*starts = append(*starts, len(rows))
		}
		if !conversationStarted && entry.activity == nil && entry.group == nil && entry.diff == nil && entry.isBlankText() {
			continue
		}
		conversationStarted = true
		if entry.status != previousStatus && len(rows) > 0 && strings.TrimSpace(ansi.Strip(rows[len(rows)-1])) != "" && (entry.status || entry.activity != nil || entry.group != nil || entry.diff != nil || !entry.isBlankText()) {
			rows = append(rows, "")
		}
		previousStatus = entry.status
		isTool := entry.activity != nil || entry.group != nil || entry.diff != nil
		if focused && isTool {
			if !collapsed {
				if len(rows) > 0 && rows[len(rows)-1] != "" {
					rows = append(rows, "")
				}
				summaryRow = len(rows)
				summaryHeight = 0
				calls = nil
			}
			if entry.activity != nil {
				calls = append(calls, entry.activity.Calls...)
			}
			if entry.group != nil {
				for _, card := range entry.group.cards {
					calls = append(calls, ActivityCall{Name: card.Name, Running: !card.Done, Failed: card.Failed, Stopped: card.Stopped})
				}
			}
			// diff is a preview of a card already counted in its tool group.
			updateSummary()
			collapsed = true
			previousActivity = true
			continue
		}
		if !focused || !entry.isBlankText() {
			collapsed = false
			summaryRow = -1
		}
		currentActivity := entry.activity != nil
		if currentActivity != previousActivity && len(rows) > 0 && rows[len(rows)-1] != "" && (currentActivity || entry.text != "" || entry.render != nil) {
			rows = append(rows, "")
		}
		previousActivity = currentActivity
		if entry.activity != nil {
			entry.activity.render(&rows, headers, width, v.AnimateTools)
			continue
		}
		if entry.diff != nil {
			headers[len(rows)] = *entry
			rows = append(rows, renderEditPreview(entry.diff, width, v.AnimateTools)...)
			continue
		}
		if entry.group != nil {
			headers[len(rows)] = *entry
			rows = append(rows, v.renderToolGroupLocked(entry.group, width)...)
			continue
		}
		rows = append(rows, entry.wrapped(width)...)
	}
	if starts != nil {
		*starts = append(*starts, len(rows))
	}

	if starts != nil {
		*starts = append(*starts, len(rows))
	}
	if v.partial != "" && (len(rows) > 0 || strings.TrimSpace(ansi.Strip(v.partial)) != "") {
		if previousStatus && len(rows) > 0 && strings.TrimSpace(ansi.Strip(rows[len(rows)-1])) != "" && strings.TrimSpace(ansi.Strip(v.partial)) != "" {
			rows = append(rows, "")
		}
		if previousActivity && len(rows) > 0 && rows[len(rows)-1] != "" {
			rows = append(rows, "")
		}
		rows = append(rows, wrapTranscriptText(v.partial, width)...)
	}
	if previousActivity && v.partial == "" && (len(v.live) > 0 || v.liveRender != nil) && len(rows) > 0 && rows[len(rows)-1] != "" {
		rows = append(rows, "")
	}
	if len(omitControls) > 0 && omitControls[0] {
		return rows, headers
	}
	if len(v.approvalNotice) > 0 && len(rows) > 0 && rows[len(rows)-1] != "" {
		rows = append(rows, "")
	}
	for _, line := range v.approvalNotice {
		rows = append(rows, strings.Split(ansi.Hardwrap(line, width-1, true), "\n")...)
	}
	if len(v.approvalNotice) > 0 && len(v.inlineSelection) > 0 && len(rows) > 0 && rows[len(rows)-1] != "" {
		rows = append(rows, "")
	}
	for _, line := range v.inlineSelection {
		rows = append(rows, ansi.Truncate(line, width-1, "…"))
	}
	return rows, headers
}

// FormatFocusedToolSummary counts explicit call metadata, preserving first-use
// order. A file-diff preview or change summary is not another tool invocation.
func FormatFocusedToolSummary(calls []ActivityCall, label, runningLabel, failedLabel, stoppedLabel string) string {
	counts := map[string]int{}
	var names []string
	running, failed, stopped := 0, 0, 0
	for _, call := range calls {
		name := singleLine(stripTerminalControls(call.Name))
		if name == "" {
			name = "?"
		}
		if counts[name] == 0 {
			names = append(names, name)
		}
		counts[name]++
		if call.Running {
			running++
		}
		if call.Stopped {
			stopped++
		} else if call.Failed {
			failed++
		}
	}
	if len(calls) == 0 {
		return label
	}
	parts := []string{fmt.Sprintf("%s · %d", label, len(calls))}
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s ×%d", name, counts[name]))
	}
	if running > 0 {
		parts = append(parts, fmt.Sprintf("%s %d", runningLabel, running))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%s %d", failedLabel, failed))
	}
	if stopped > 0 {
		parts = append(parts, fmt.Sprintf("%s %d", stoppedLabel, stopped))
	}
	return strings.Join(parts, " · ")
}

func focusedToolMarker(calls []ActivityCall) string {
	running, succeeded, failed := false, false, false
	for _, call := range calls {
		if call.Running {
			running = true
		}
		if call.Failed || call.Stopped {
			failed = true
		} else if !call.Running {
			succeeded = true
		}
	}
	if succeeded && failed {
		return "✓✗"
	}
	if running {
		return "▸"
	}
	if failed {
		return "✗"
	}
	return "✓"
}

func focusedToolSummary(calls []ActivityCall) string {
	return FormatFocusedToolSummary(calls, "Tool activity", "running", "failed", "stopped")
}

func (v *ChatWindow) renderToolGroupLocked(group *toolGroup, width int) []string {
	names := make([]string, 0, len(group.cards))
	failed, stopped, done := 0, 0, 0
	var running *ToolCard
	for _, card := range group.cards {
		names = append(names, card.Name)
		if card.Done {
			done++
		} else {
			running = card
		}
		if card.Failed {
			failed++
		}
		if card.Stopped {
			stopped++
		}
	}
	marker := "▸"
	if group.expanded {
		marker = "▾"
	}
	var header string
	if running != nil {
		prefix := fmt.Sprintf("%s %d/%d · ", marker, done, len(group.cards))
		if failed > 0 {
			prefix = fmt.Sprintf("%s %d/%d · ✗ %d · ", marker, done, len(group.cards), failed)
		}
		if remaining := width - 1 - visibleWidth(prefix); remaining > 0 {
			title := ansi.Truncate(strings.Join(strings.Fields(ansi.Strip(running.Title)), " "), remaining, "…")
			if v.AnimateTools {
				title = toolShimmer(title, group.phase)
			}
			header = prefix + title
		} else {
			header = ansi.Truncate(strings.TrimSuffix(prefix, " · "), width-1, "…")
		}
	} else {
		label := v.ToolGroupLabel
		if label == nil {
			label = defaultToolGroupLabel
		}
		prefix := fmt.Sprintf("%s %d · ", marker, len(group.cards))
		if failed > 0 || stopped > 0 {
			prefix = fmt.Sprintf("%s %d", marker, len(group.cards))
			if failed > 0 {
				prefix += fmt.Sprintf(" · ✗ %d", failed)
			}
			if stopped > 0 {
				prefix += fmt.Sprintf(" · ■ %d", stopped)
			}
			prefix += " · "
		}
		pal := theme.Current()
		header = "\x1b[" + pal.Muted + "m" + ansi.Truncate(prefix+label(names, failed, stopped), width-1, "…") + "\x1b[0m"
	}
	rows := []string{header}
	for _, card := range group.cards {
		if group.expanded && !card.hasDiff() {
			rows = append(rows, renderToolCard(card, true, width)...)
		}
	}
	return rows
}

func (card *ToolCard) hasDiff() bool {
	return card.diffAdded+card.diffRemoved > 0
}

func renderEditPreview(card *ToolCard, width int, color bool) []string {
	added, removed := card.diffAdded, card.diffRemoved
	pal := theme.Current()
	style := func(shade, text string) string {
		if !color || shade == "" {
			return text
		}
		return "\x1b[" + shade + "m" + text + "\x1b[0m"
	}
	limit := max(1, width-1)
	title := safeTopLine(ansi.Strip(card.Title), 1<<20)
	count := fmt.Sprintf(" (+%d/-%d)", added, removed)
	if strings.HasSuffix(card.Output, "… diff truncated") {
		count = fmt.Sprintf(" (+%d/-%d…)", added, removed)
	}
	marker := "▸ "
	if card.diffOpen {
		marker = "▾ "
	}
	header := marker + ansi.Truncate(title, max(0, limit-visibleWidth(count)-2), "…") + count
	rows := []string{style(pal.Tool, ansi.Truncate(header, limit, "…"))}
	if !card.diffOpen {
		return rows
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(card.Output, "\n"), "\n") {
		shade := pal.DiffContext
		switch {
		case strings.HasPrefix(line, "+"):
			shade = pal.DiffAdded
		case strings.HasPrefix(line, "-"):
			shade = pal.DiffRemoved
		}
		line = strings.ReplaceAll(line, "\t", "    ")
		line = safeTopLine(line, 1<<20)
		for _, part := range strings.Split(ansi.Hardwrap(line, max(1, limit-2), true), "\n") {
			rows = append(rows, ansi.Truncate(style(pal.Tool, "│ ")+style(shade, part), limit, "…"))
		}
	}
	return append(rows, style(pal.Tool, ansi.Truncate("╰─", limit, "")))
}

// toolShimmer moves a two-cell highlight across the title without splitting graphemes.
func toolShimmer(title string, phase int) string {
	pal := theme.Current()
	highlight := pal.Foreground
	if highlight == "" {
		highlight = "39"
	}
	head := phase%(visibleWidth(title)+4) - 1
	var b strings.Builder
	b.WriteString("\x1b[" + pal.Info + "m")
	cells := uniseg.NewGraphemes(title)
	column := 0
	for cells.Next() {
		end := column + cells.Width()
		if end > head && column < head+2 {
			b.WriteString("\x1b[1;" + highlight + "m")
			b.WriteString(cells.Str())
			b.WriteString("\x1b[22;" + pal.Info + "m")
		} else {
			b.WriteString(cells.Str())
		}
		column = end
	}
	b.WriteString("\x1b[0m")
	return b.String()
}

func defaultToolGroupLabel(names []string, failed, stopped int) string {
	counts := make(map[string]int)
	for _, name := range names {
		counts[name]++
	}
	var parts []string
	appendCount := func(count int, one, many string) {
		if count == 1 {
			parts = append(parts, one)
		} else if count > 1 {
			parts = append(parts, fmt.Sprintf(many, count))
		}
	}
	appendCount(counts["shell"]+counts["bash"], "ran 1 command", "ran %d commands")
	appendCount(counts["read"]+counts["read_file"], "read 1 file", "read %d files")
	appendCount(counts["write"], "wrote 1 file", "wrote %d files")
	appendCount(counts["edit"], "edited 1 file", "edited %d files")
	appendCount(counts["grep"]+counts["find"], "searched once", "searched %d times")
	appendCount(counts["ls"], "listed 1 directory", "listed %d directories")
	known := map[string]bool{"shell": true, "bash": true, "read": true, "read_file": true, "write": true, "edit": true, "grep": true, "find": true, "ls": true}
	var other []string
	for name, count := range counts {
		if !known[name] {
			other = append(other, fmt.Sprintf("%s ×%d", name, count))
		}
	}
	sort.Strings(other)
	parts = append(parts, other...)
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if stopped > 0 {
		parts = append(parts, fmt.Sprintf("%d stopped", stopped))
	}
	return strings.Join(parts, " · ")
}

func renderToolCard(card *ToolCard, expanded bool, width int) []string {
	if width < 8 {
		width = 8
	}
	showFull := expanded || card.Failed
	pal := theme.Current()
	style := func(code, text string) string {
		if code == "" {
			return text
		}
		return "\x1b[" + code + "m" + text + "\x1b[0m"
	}
	border := style(pal.Tool, "│")
	wrap := func(prefix string, prefixWidth int, text string) []string {
		if text == "" {
			return nil
		}
		wrapped := strings.Split(ansi.Hardwrap(text, max(1, width-prefixWidth-1), true), "\n")
		for i := range wrapped {
			wrapped[i] = prefix + wrapped[i]
		}
		return wrapped
	}
	outputLines := strings.Split(strings.TrimSuffix(card.Output, "\n"), "\n")
	if card.Output == "" {
		outputLines = nil
	}
	commandLines := strings.Split(strings.TrimSuffix(card.Title, "\n"), "\n")
	if !showFull {
		mark := style(pal.Success, "✓")
		elapsed := "Took " + formatCardDuration(card.Duration)
		if !card.Done {
			mark = style(pal.Muted, "…")
			elapsed = fmt.Sprintf("%.1fs", time.Since(card.StartedAt).Seconds())
		} else if card.Failed {
			mark = style(pal.Error, "✗")
		}
		preview := strings.Join(strings.Fields(commandLines[0]), " ")
		line := mark + " " + preview
		if len(commandLines) > 1 {
			line += style(pal.Muted, fmt.Sprintf(" · +%d command lines", len(commandLines)-1))
		}
		if len(outputLines) > 1 {
			line += style(pal.Muted, fmt.Sprintf(" · %d lines", len(outputLines)))
		} else if len(outputLines) == 1 && strings.TrimSpace(outputLines[0]) != "" {
			line += style(pal.Muted, " · "+strings.TrimSpace(outputLines[0]))
		}
		line += style(pal.Muted, " · "+elapsed)
		if len(commandLines) > 1 || len(outputLines) > 1 || ansi.StringWidth(line) > width-1 {
			hint := style(pal.Muted, " · Ctrl+O")
			line = ansi.Truncate(line, max(1, width-1-ansi.StringWidth(hint)), "…") + hint
		} else {
			line = ansi.Truncate(line, width-1, "…")
		}
		return []string{line}
	}
	titleRows := strings.Split(ansi.Hardwrap(card.Title, max(1, width-4), true), "\n")
	rows := make([]string, 0, len(titleRows)+len(outputLines)+4)
	for i, line := range titleRows {
		if i == 0 {
			rows = append(rows, style(pal.Tool, "╭─ ")+style(pal.Tool, line))
		} else {
			rows = append(rows, border+"  "+style(pal.Tool, line))
		}
	}
	if showFull && card.Arguments != "" {
		rows = append(rows, wrap(border+" ", 2, "Arguments:")...)
		for _, line := range strings.Split(strings.TrimSuffix(card.Arguments, "\n"), "\n") {
			rows = append(rows, wrap(border+"   ", 4, line)...)
		}
	}
	shown := outputLines
	limit := card.PreviewLines
	if !showFull && len(shown) > limit {
		if card.PreviewTail {
			shown = shown[len(shown)-limit:]
		} else {
			shown = shown[:limit]
		}
	}
	for _, line := range shown {
		rows = append(rows, wrap(border+" ", 2, style(pal.Muted, line))...)
	}
	hidden := len(outputLines) - len(shown)
	if hidden > 0 || expanded && !card.Failed && (len(outputLines) > limit || card.Arguments != "") {
		hint := fmt.Sprintf("... (%d more lines, Ctrl+O to expand)", hidden)
		if expanded {
			hint = "Ctrl+O to collapse"
		}
		rows = append(rows, wrap(border+" ", 2, style(pal.Muted, hint))...)
	}
	status := "Running"
	if card.Done {
		status = "Took " + formatCardDuration(card.Duration)
		if card.Stopped {
			status = style(pal.Muted, "Stopped · "+formatCardDuration(card.Duration))
		} else if card.Failed {
			status = style(pal.Error, "Failed · ") + style(pal.Muted, formatCardDuration(card.Duration))
		} else {
			status = style(pal.Muted, status)
		}
	} else {
		status = style(pal.Muted, fmt.Sprintf("Running · %.1fs", time.Since(card.StartedAt).Seconds()))
	}
	rows = append(rows, style(pal.Tool, "╰─ ")+status)
	return rows
}

func formatCardDuration(duration time.Duration) string {
	if duration < time.Minute {
		return fmt.Sprintf("%.1fs", duration.Seconds())
	}
	return fmt.Sprintf("%dm %02ds", int(duration/time.Minute), int(duration/time.Second)%60)
}

func (v *ChatWindow) ScrollLines(lines int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.flushQueuedScrollLocked()
	v.offset = max(0, v.offset+lines)
	_ = v.paintLocked()
}

// QueueScrollLines coalesces rapid mouse-wheel packets into short paint bursts,
// leaving the input loop responsive to Esc while the user scrolls quickly.
func (v *ChatWindow) QueueScrollLines(lines int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.pendingScrollLines += lines
	if v.pendingScrollTimer != nil {
		return
	}
	epoch := v.pendingScrollEpoch
	v.pendingScrollTimer = time.AfterFunc(35*time.Millisecond, func() {
		v.flushQueuedScroll(epoch)
	})
}

func (v *ChatWindow) flushQueuedScroll(epoch uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if epoch != v.pendingScrollEpoch {
		return
	}
	v.pendingScrollTimer = nil
	v.applyQueuedScrollLocked()
	_ = v.paintLocked()
}

func (v *ChatWindow) applyQueuedScrollLocked() {
	v.offset = max(0, v.offset+v.pendingScrollLines)
	v.pendingScrollLines = 0
}

func (v *ChatWindow) flushQueuedScrollLocked() {
	v.pendingScrollEpoch++
	if v.pendingScrollTimer != nil {
		v.pendingScrollTimer.Stop()
		v.pendingScrollTimer = nil
	}
	v.applyQueuedScrollLocked()
}

// FlushPendingScroll applies buffered wheel movement before a mode transition
// or another scroll command so an old timer cannot overwrite the new position.
func (v *ChatWindow) FlushPendingScroll() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.flushQueuedScrollLocked()
	_ = v.paintLocked()
}

// CancelPendingScroll drops buffered wheel movement after Esc interrupts a
// rapid scroll burst.
func (v *ChatWindow) CancelPendingScroll() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.pendingScrollEpoch++
	if v.pendingScrollTimer != nil {
		v.pendingScrollTimer.Stop()
		v.pendingScrollTimer = nil
	}
	v.pendingScrollLines = 0
	_ = v.paintLocked()
}

func (v *ChatWindow) Paint(invalidate bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if invalidate {
		v.previous = nil
	}
	_ = v.paintLocked()
}

// RestoreRegion restores affected rows from the last painted viewport. A whole
// row must be restored because either card edge may have covered half a glyph.
// This does not clear the frame, change its layout or move the viewport.
func (v *ChatWindow) RestoreRegion(top, left, width, height int) {
	if width < 1 || height < 1 || left < 1 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.paintOverlayLocked(top, 1, make([]string, height))
}

// PaintOverlay composes the card and the original row in cell coordinates before
// sending it to the terminal. Clipped wide glyphs become theme-colored spaces;
// neither the card nor its removal can leave a half glyph outside its bounds.
func (v *ChatWindow) PaintOverlay(top, left int, rows []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.paintOverlayLocked(top, left, rows)
}

func (v *ChatWindow) paintOverlayLocked(top, left int, rows []string) {
	width, _, _ := v.region()
	if left < 1 || width < 2 {
		return
	}
	var frame strings.Builder
	frame.WriteString("7")
	for n, overlay := range rows {
		y := top + n
		i := y - v.lastTop
		if i < 0 || i >= len(v.previous) {
			continue
		}
		line := composeOverlayRow(v.previous[i], overlay, left, width-1, themeBackgroundSeq())
		fmt.Fprintf(&frame, "[%d;1H[0m%s%s", y, themeBackgroundSeq(), line)
	}
	frame.WriteString("[0m8")
	_ = writeSynchronizedFrame(v.out, frame.String())
}

// Compose a rectangle into a complete row, keeping wide glyphs intact.
func composeOverlayRow(original, overlay string, left, width int, background string) string {
	if overlay == "" {
		return screenCellSlice(original, 0, width, background)
	}
	start := left - 1
	end := start + ansi.StringWidth(overlay)
	return screenCellSlice(original, 0, start, background) + "\x1b[0m" + background + overlay +
		"\x1b[0m" + background + screenCellSlice(original, end, width, background)
}

// screenCellSlice preserves cell positions, styles and grapheme boundaries.
// ansi.Cut can include the whole double-width glyph when start points at its
// second cell, making the returned slice one column too wide.
func screenCellSlice(row string, start, end int, background string) string {
	if end <= start {
		return ""
	}
	var out strings.Builder
	column, filled := 0, 0
	for len(row) > 0 {
		seq, width, n, _ := ansi.DecodeSequence(row, 0, nil)
		if n == 0 {
			break
		}
		row = row[n:]
		if width == 0 {
			out.WriteString(seq)
			continue
		}
		lo, hi := max(start, column), min(end, column+width)
		if hi > lo {
			if lo == column && hi == column+width {
				out.WriteString(seq)
			} else {
				out.WriteString(strings.Repeat(" ", hi-lo))
			}
			filled += hi - lo
		}
		column += width
	}
	out.WriteString("\x1b[0m" + background)
	out.WriteString(strings.Repeat(" ", end-start-filled))
	return out.String()
}

func (v *ChatWindow) Reset() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.pendingScrollEpoch++
	if v.pendingScrollTimer != nil {
		v.pendingScrollTimer.Stop()
		v.pendingScrollTimer = nil
	}
	v.pendingScrollLines = 0
	v.entries = nil
	v.cursorWidth = 0
	v.toolCards = nil
	v.activeToolGroup = nil
	v.toolsExpanded = false
	v.partial = ""
	v.pending = ""
	v.live = nil
	v.liveRender = nil
	v.liveWidth = 0
	v.liveTheme = ""
	v.offset = 0
	v.previous = nil
	_ = v.paintLocked()
}

// Batch groups a synchronous document update into one paint. The callback
// can use the regular ChatWindow methods, including nested batches.
func (v *ChatWindow) Batch(update func()) {
	v.mu.Lock()
	v.paintHolds++
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.paintHolds--
		_ = v.paintLocked()
	}()
	update()
}

// chromeLocked computes the body content width and optional chrome matching
// the transcript reader so switching between Normal and Insert mode keeps the
// gutter, scrollbar and line wrapping stationary.
func (v *ChatWindow) chromeLocked(width, _ int) (contentWidth, gutterWidth int, scrollbar bool) {
	contentWidth = width
	if v.ShowScrollbar && width >= 8 {
		scrollbar = true
		contentWidth--
	}
	if v.RelativeLineNumbers != nil && v.RelativeLineNumbers() && width >= 20 {
		contentWidth, gutterWidth = relativeContentWidth(contentWidth, func(w int) int {
			rows := append(v.documentRowsLocked(w), v.liveRowsLocked(w)...)
			for len(rows) > 1 && rows[len(rows)-1] == "" {
				rows = rows[:len(rows)-1]
			}
			return max(1, len(rows))
		})
	}
	return max(1, contentWidth), gutterWidth, scrollbar
}

func (v *ChatWindow) viewportChromeLocked() (contentWidth, gutterWidth int, scrollbar bool) {
	width, top, bottom := v.region()
	return v.chromeLocked(width, max(1, bottom-top+1))
}

func (v *ChatWindow) paintLocked() error {
	if v.reading || v.paintHolds > 0 {
		return nil
	}
	width, top, bottom := v.region()
	if width < 2 || top < 1 || bottom < top {
		return nil
	}
	height := bottom - top + 1
	contentWidth, gutterWidth, showScrollbar := v.chromeLocked(width, height)
	document := v.documentRowsLocked(contentWidth)
	document = append(document, v.liveRowsLocked(contentWidth)...)
	if gutterWidth > 0 {
		for len(document) > 1 && document[len(document)-1] == "" {
			document = document[:len(document)-1]
		}
	}
	v.offset = min(v.offset, max(0, len(document)-height))
	end := len(document) - v.offset
	start := max(0, end-height)
	rows := make([]string, height)
	copy(rows, document[start:end])
	if len(v.inlineSelection) > 0 && v.offset == 0 && end-start < height {
		count := min(len(v.inlineSelection), end-start)
		copy(rows[height-count:], rows[end-start-count:end-start])
		clear(rows[end-start-count : height-count])
	}
	if v.selecting {
		copy(rows, v.selectionViewport)
		for i := range rows {
			rows[i] = highlightSelection(rows[i], i, v.selectionRow1, v.selectionCol1, v.selectionRow2, v.selectionCol2)
		}
	}
	if gutterWidth > 0 && !v.selecting {
		cursorRow := max(0, len(document)-1)
		if v.cursorWidth == contentWidth && v.cursorRow >= 0 && v.cursorRow < len(document) {
			cursorRow = v.cursorRow
		}
		populated := min(height, end-start)
		for i := 0; i < populated; i++ {
			gutter := renderRelativeLineNumber(start+i, cursorRow, gutterWidth, v.Color)
			rows[i] = gutter + rows[i]
		}
		for i := populated; i < height; i++ {
			rows[i] = renderLineNumberMarker("~", gutterWidth, v.Color)
		}
	}
	if v.CornerBadges != nil && !v.selecting {
		if badges := v.CornerBadges(); len(badges) > 0 {
			rightLimit := width
			if showScrollbar {
				rightLimit = width - 1
			}
			applyCornerBadges(rows, badges, rightLimit, v.Color, themeBackgroundSeq())
		}
	}
	barHeight := 0
	if showScrollbar && !v.selecting {
		var barStart int
		barStart, barHeight = scrollbarThumb(start, height, len(document))
		if barHeight > 0 {
			for i := 0; i < height; i++ {
				glyph, style := "░", theme.Current().ScrollbarTrackBG
				if i >= barStart && i < barStart+barHeight {
					glyph, style = "█", theme.Current().ScrollbarThumbBG
				}
				if v.Color && style != "" {
					glyph = "\x1b[0;" + style + "m \x1b[0m"
				}
				rows[i] = ansi.Cut(rows[i], 0, width-1)
				rows[i] += strings.Repeat(" ", max(0, width-1-ansi.StringWidth(rows[i]))) + glyph
			}
		}
	}
	fullWidthRow := barHeight > 0 || (v.selecting && showScrollbar)
	var frame strings.Builder
	frame.WriteString("\x1b7")
	for i, row := range rows {
		if v.lastTop != top || v.lastWidth != width || len(v.previous) != height || v.previous[i] != row {
			fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[0m%s", top+i, themeBackgroundSeq())
			fg, bg := documentColors(theme.Current(), true)
			if fullWidthRow {
				writeVisibleRow(&frame, row, width, fg, bg)
			} else {
				writeVisibleRow(&frame, ansi.Truncate(row, width-1, ""), width, fg, bg)
			}
		}
	}
	var err error
	if frame.Len() > len("\x1b7") {
		frame.WriteString("\x1b[0m\x1b8")
		err = writeSynchronizedFrame(v.out, frame.String())
	}
	v.previous = rows
	v.lastTop = top
	v.lastWidth = width
	return err
}
