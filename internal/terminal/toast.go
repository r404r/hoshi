package terminal

import (
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
)

// ToastLevel classifies transient top-right notifications.
type ToastLevel int

const (
	ToastInfo ToastLevel = iota
	ToastWarning
	ToastError
)

const defaultToastTTL = 3 * time.Second

// CornerBadge describes a tmux-style floating pill pinned to the top-right of
// the transcript viewport. Persistent badges track live state (such as new rows
// below); non-persistent badges are transient toasts that expire automatically.
type CornerBadge struct {
	Text       string
	Level      ToastLevel
	Persistent bool
	Action     string
	Expires    time.Time
}

type cornerHit struct {
	row      int
	startCol int
	endCol   int
	action   string
}

// ShowToast displays a non-blocking top-right notification that expires after
// ttl (default 3s) without polluting the conversation transcript.
func (e *Editor) ShowToast(text string, level ToastLevel, ttl ...time.Duration) {
	if e == nil {
		return
	}
	clean := singleLine(strings.TrimSpace(ansi.Strip(text)))
	if clean == "" {
		return
	}
	dur := defaultToastTTL
	if len(ttl) > 0 && ttl[0] > 0 {
		dur = ttl[0]
	}
	e.toastMu.Lock()
	e.toast = CornerBadge{
		Text:    clean,
		Level:   level,
		Action:  "dismiss",
		Expires: time.Now().Add(dur),
	}
	e.toastActive = true
	e.toastMu.Unlock()
	if e.PaintBody != nil {
		e.PaintBody()
	}
}

// ClearToast dismisses the current transient toast immediately.
func (e *Editor) ClearToast() {
	if e == nil {
		return
	}
	e.toastMu.Lock()
	had := e.toastActive
	e.toastActive = false
	e.toast = CornerBadge{}
	e.toastMu.Unlock()
	if had && e.PaintBody != nil {
		e.PaintBody()
	}
}

// ActiveToast returns the current non-expired toast, clearing it if expired.
func (e *Editor) ActiveToast() (CornerBadge, bool) {
	if e == nil {
		return CornerBadge{}, false
	}
	e.toastMu.Lock()
	defer e.toastMu.Unlock()
	if !e.toastActive {
		return CornerBadge{}, false
	}
	if !e.toast.Expires.IsZero() && time.Now().After(e.toast.Expires) {
		e.toastActive = false
		e.toast = CornerBadge{}
		return CornerBadge{}, false
	}
	return e.toast, true
}

// CornerBadges returns the transient top-right badges owned by the editor.
func (e *Editor) CornerBadges() []CornerBadge {
	if toast, ok := e.ActiveToast(); ok {
		return []CornerBadge{toast}
	}
	return nil
}

func renderCornerPill(badge CornerBadge, maxWidth int, color bool) string {
	if maxWidth < 3 {
		return ""
	}
	text := ansi.Truncate(singleLine(badge.Text), max(1, maxWidth-2), "…")
	if text == "" {
		return ""
	}
	body := " " + text + " "
	if !color {
		return body
	}
	pal := theme.Current()
	var codes []string
	if badge.Persistent {
		if pal.BadgeFG != "" {
			codes = append(codes, pal.BadgeFG)
		}
		if pal.BadgeBG != "" {
			codes = append(codes, pal.BadgeBG)
		}
	} else {
		fg := pal.NoticeFG
		switch badge.Level {
		case ToastError:
			if pal.Error != "" {
				fg = pal.Error
			}
		case ToastWarning:
			if pal.Warning != "" {
				fg = pal.Warning
			}
		}
		if fg != "" {
			codes = append(codes, fg)
		}
		if pal.NoticeBG != "" {
			codes = append(codes, pal.NoticeBG)
		}
	}
	if len(codes) == 0 {
		codes = append(codes, "7")
	}
	return "\x1b[" + strings.Join(codes, ";") + "m" + body + "\x1b[0m"
}

// applyCornerBadges composites right-aligned pills onto the top rows of lines
// without stealing viewport height or splitting wide glyphs.
func applyCornerBadges(lines []string, badges []CornerBadge, rightLimit int, color bool, bg string) []cornerHit {
	if len(lines) == 0 || len(badges) == 0 || rightLimit < 4 {
		return nil
	}
	maxPillWidth := min(rightLimit, max(12, rightLimit*2/3))
	hits := make([]cornerHit, 0, min(len(lines), len(badges)))
	for i, badge := range badges {
		if i >= len(lines) {
			break
		}
		pill := renderCornerPill(badge, maxPillWidth, color)
		if pill == "" {
			continue
		}
		pillWidth := ansi.StringWidth(pill)
		left := max(1, rightLimit-pillWidth+1)
		lines[i] = composeOverlayRow(lines[i], pill, left, rightLimit, bg)
		hits = append(hits, cornerHit{
			row:      i,
			startCol: left - 1,
			endCol:   left - 1 + pillWidth,
			action:   badge.Action,
		})
	}
	return hits
}
