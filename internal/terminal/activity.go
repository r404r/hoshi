package terminal

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
	"strings"
	"time"
)

// ActivityCall is structured tool metadata for local, lossless summaries.
// Names are tool identifiers only; arguments and results are never included.
type ActivityCall struct {
	Name                     string
	Running, Failed, Stopped bool
}

type Activity struct {
	Calls             []ActivityCall
	Title, Note, Body string
	Children          []Activity
	Start             time.Time
	Open, Command     bool
	Marker            string
	ListLimit         int
	More              string
}

func (x *Activity) expand(on bool) {
	x.Open = on
	for i := range x.Children {
		x.Children[i].expand(on)
	}
}
func (v *ChatWindow) PutActivity(old *Activity, x Activity) *Activity {
	v.mu.Lock()
	defer v.mu.Unlock()
	restore := v.toolAnchorLocked()
	if old == nil {
		old = new(Activity)
		if v.partial != "" {
			v.entries = append(v.entries, chatEntry{text: v.partial})
			v.partial = ""
		}
		v.entries = append(v.entries, chatEntry{activity: old})
		if v.toolsExpanded {
			x.expand(true)
		}
	} else {
		x.Open = old.Open || (!old.Start.IsZero() && x.Start.IsZero() && x.Open && old.Body == "")
		for i := range x.Children {
			if i < len(old.Children) {
				x.Children[i].Open = old.Children[i].Open
			} else if v.toolsExpanded {
				x.Children[i].expand(true)
			}
		}
	}
	*old = x
	restore()
	_ = v.paintLocked()
	return old
}

// compactMiddle keeps both ends of a long activity summary visible. The full
// title remains in Activity and is rendered when the row is expanded.
func compactMiddle(s string, width int) string {
	s = singleLine(stripTerminalControls(ansi.Strip(s)))
	if width <= 0 || ansi.StringWidth(s) <= width {
		return s
	}
	const ellipsis = " … "
	if width <= ansi.StringWidth(ellipsis)+2 {
		return ansi.Truncate(s, width, "…")
	}
	left := (width - ansi.StringWidth(ellipsis)) * 3 / 5
	right := width - ansi.StringWidth(ellipsis) - left
	suffix := ansi.TruncateLeft(s, ansi.StringWidth(s)-right, "")
	return ansi.Truncate(s, width-ansi.StringWidth(ellipsis+suffix), "") + ellipsis + suffix
}

func (x *Activity) render(rows *[]string, h map[int]chatEntry, w int, color bool) {
	p := theme.Current()
	lineWithMarker := func(marker, s, c string) {
		s = safeTopLine(ansi.Strip(s), 1<<20)
		indent := ChatIndent
		if w < 5 {
			indent = ""
			marker = ""
		}
		prefix := indent
		if marker != "" {
			prefix += marker
		}
		parts := strings.Split(ansi.Hardwrap(s, max(1, w-ansi.StringWidth(prefix)), true), "\n")
		for i, part := range parts {
			rowPrefix := indent
			if i == 0 && marker != "" {
				rowPrefix += marker
			}
			r := rowPrefix + part
			if color {
				r = "\x1b[" + c + "m" + r + "\x1b[0m"
			}
			*rows = append(*rows, r)
		}
	}
	line := func(s, c string) { lineWithMarker("", s, c) }
	if x.ListLimit > 0 {
		line(x.Title, p.Tool)
		n := len(x.Children)
		if !x.Open {
			n = min(n, x.ListLimit)
		}
		for i := 0; i < n; i++ {
			x.Children[i].render(rows, h, w, color)
		}
		if n < len(x.Children) {
			line(x.More, p.Muted)
		}
		return
	}
	m := x.Marker
	if m == "" {
		m = "· "
	}
	h[len(*rows)] = chatEntry{fold: &x.Open}
	t := x.Title
	c := p.Muted
	switch m {
	case "+ ", "󰝒 ":
		c = p.Success
	case "󰑓 ":
		c = p.Warning
	case "~ ", " ", " ", "✓ ", "󰈔 ", "󰒓 ", "󰆍 ":
		c = p.Tool
	}
	if !x.Start.IsZero() {
		t += " · " + formatCardDuration(time.Since(x.Start))
		c = p.Tool
	} else if strings.HasPrefix(t, "✗") {
		c = p.Error
	} else if strings.HasPrefix(t, "!") {
		c = p.Warning
	} else if strings.HasPrefix(t, "✓") {
		c = p.Success
	}
	if strings.HasPrefix(t, "✗ ") {
		m = " "
		t = "Error: " + strings.TrimPrefix(t, "✗ ")
	} else if strings.HasPrefix(t, "! ") {
		m = " "
		t = "Warning: " + strings.TrimPrefix(t, "! ")
	} else if strings.HasPrefix(t, "✓ ") {
		t = strings.TrimPrefix(t, "✓ ")
	} else if strings.HasPrefix(t, "… ") {
		t = strings.TrimPrefix(t, "… ")
	}
	t = strings.TrimSuffix(t, " · ✓")
	if !x.Open && x.Command {
		t = compactMiddle(t, max(1, w-5))
	}
	lineWithMarker(m, t, c)
	if x.Note != "" {
		note := x.Note
		if !x.Open && x.Command {
			note = compactMiddle(note, max(1, w-9))
		}
		line("  └ "+note, c)
	}
	if !x.Open {
		return
	}
	if x.Body != "" {
		for s := range strings.SplitSeq(x.Body, "\n") {
			shade := p.DiffContext
			if strings.HasPrefix(s, "+") {
				shade = p.DiffAdded
			} else if strings.HasPrefix(s, "-") {
				shade = p.DiffRemoved
			}
			line("  │ "+s, shade)
		}
	}
	for i := range x.Children {
		child := &x.Children[i]
		title := child.Title
		child.Title = "  " + title
		child.render(rows, h, w, color)
		child.Title = title
	}
}
