package terminal

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/theme"
	"github.com/rivo/uniseg"
)

// Footer describes the status pinned under the editor. Input and Output are
// cumulative session counters; SessionTokens includes cached tokens. Context
// usage is independent of cumulative usage. Unknown values are omitted or
// shown as "?" for the context percentage.
type Footer struct {
	Path, Provider, Model, Thinking string
	Harness                         string
	Input, Output                   int
	CacheRead, CacheWrite           int
	CacheHit                        *float64
	Cost                            *float64
	ContextPercent                  *float64
	ContextWindow                   int
	Auto                            bool
	Color                           bool
	ToolsOff                        bool
	Style                           string
	StatusRight                     string
	ShowTheme                       bool
	SessionTokens                   int
	LastOutput                      int
	Elapsed                         time.Duration
	ReadingProgress                 string
}

// FormatTokens prints compact counts the same way pi's formatTokens does.
func FormatTokens(count int) string {
	if count < 0 {
		count = 0
	}
	switch {
	case count < 1000:
		return strconv.Itoa(count)
	case count < 10000:
		return strconv.FormatFloat(float64(count)/1000, 'f', 1, 64) + "k"
	case count < 1_000_000:
		return strconv.Itoa(int(math.Round(float64(count)/1000))) + "k"
	case count < 10_000_000:
		return strconv.FormatFloat(float64(count)/1_000_000, 'f', 1, 64) + "M"
	default:
		return strconv.Itoa(int(math.Round(float64(count)/1_000_000))) + "M"
	}
}

// RenderFooter returns the path line and the stats line, each fitting width.
func RenderFooter(f Footer, width int) []string {
	if width < 1 {
		return nil
	}
	path := truncatePlain(f.Path, width)
	if f.Color {
		path = dimText(path)
	}
	return []string{path, RenderStatusBar(f, width)}
}

// RenderStatusBar returns the single pinned bottom line with context/usage on
// the left and model/mode on the right.
func RenderStatusBar(f Footer, width int) string {
	if width < 1 {
		return ""
	}
	left, right := footerParts(f, width)
	pal := theme.Current()
	// Use only the existing gap; keep metric priorities and click targets unchanged.
	if f.ShowTheme && f.StatusRight == "" && f.ReadingProgress == "" && pal.Name != "" {
		label := "theme:" + pal.Name + "  "
		if visibleWidth(left)+2+visibleWidth(label)+visibleWidth(right) <= width {
			right = label + right
		}
	}
	line := placeFooter(left, right, width)
	if f.ReadingProgress != "" && visibleWidth(f.ReadingProgress) <= width {
		room := width - visibleWidth(f.ReadingProgress)
		left = truncatePlain(left, max(0, room-2))
		line = left + strings.Repeat(" ", max(0, width-visibleWidth(left)-visibleWidth(f.ReadingProgress))) + f.ReadingProgress
	}
	if f.Color {
		foreground := pal.Muted
		if pal.FooterBG != "" {
			line = paintFooterBar(line, width, pal)
			foreground = pal.FooterFG
		} else {
			line = "\x1b[" + pal.Muted + "m" + line + "\x1b[39m"
		}
		if f.ContextPercent != nil {
			warning := ""
			if *f.ContextPercent > 90 {
				warning = pal.Error
			} else if *f.ContextPercent > 70 {
				warning = pal.Warning
			}
			chip := contextChip(f)
			if warning != "" && strings.Contains(line, chip) {
				restore := "\x1b[39m"
				if foreground != "" {
					restore += "\x1b[" + foreground + "m"
				}
				line = strings.Replace(line, chip, "\x1b["+warning+"m"+chip+restore, 1)
			}
		}
	}
	return line
}

func footerParts(f Footer, width int) (string, string) {
	left := footerStats(f)
	right := f.StatusRight
	if right == "" {
		right = shortModelName(f.Model)
	}
	if right == "" {
		right = "no-model"
	}
	if f.StatusRight == "" && f.Thinking != "" {
		right += " • " + f.Thinking
	}
	if f.StatusRight == "" && f.Harness != "" {
		right += " • " + f.Harness
	}
	// Drop secondary metrics first on narrow terminals to keep the model and
	// context visible rather than cutting the status bar in the middle.
	if f.Cost != nil && visibleWidth(left)+2+visibleWidth(right) > width {
		f.Cost = nil
		left = footerStats(f)
	}
	if f.Elapsed > 0 && visibleWidth(left)+2+visibleWidth(right) > width {
		f.Elapsed = 0
		left = footerStats(f)
	}
	return left, right
}

// shortModelName drops repository or provider namespaces without altering the
// actual model identifier or its quantization/version suffix.
func shortModelName(model string) string {
	model = strings.TrimRight(strings.TrimSpace(model), "/")
	if i := strings.LastIndexByte(model, '/'); i >= 0 {
		return model[i+1:]
	}
	return model
}

// RenderHeader formats a single top line with title on the left and context
// info (such as directory, branch, and session) right-aligned on the right.
func RenderHeader(title, right string, width int, color bool) string {
	if width < 1 {
		return ""
	}
	left := truncatePlain(title, width)
	leftWidth := visibleWidth(left)
	const gap = 2
	room := width - leftWidth - gap
	var rightText string
	if room > 0 && right != "" {
		rightText = truncatePlain(right, room)
	}
	pad := 0
	if rightText != "" {
		pad = max(gap, width-leftWidth-visibleWidth(rightText))
	}
	if color {
		styledLeft := "\x1b[" + theme.Current().Accent + "m" + left + "\x1b[0m"
		if rightText == "" {
			return styledLeft
		}
		return styledLeft + strings.Repeat(" ", pad) + dimText(rightText)
	}
	if rightText == "" {
		return left
	}
	return left + strings.Repeat(" ", pad) + rightText
}

func footerStats(f Footer) string {
	parts := []string{contextChip(f)}
	if f.LastOutput > 0 {
		parts = append(parts, "↓"+FormatTokens(f.LastOutput))
	}
	if f.Elapsed > 0 {
		parts = append(parts, fmt.Sprintf("%.1fs", f.Elapsed.Seconds()))
		if f.LastOutput > 0 {
			parts = append(parts, fmt.Sprintf("%.0ft/s", float64(f.LastOutput)/f.Elapsed.Seconds()))
		}
	}
	if f.Cost != nil {
		if *f.Cost > 0 && *f.Cost < 0.001 {
			parts = append(parts, fmt.Sprintf("$%.6f", *f.Cost))
		} else {
			parts = append(parts, fmt.Sprintf("$%.3f", *f.Cost))
		}
	}
	return strings.Join(parts, " ")
}

// FooterStatsWidth is the displayed cell width of the left-hand status.
func FooterStatsWidth(f Footer, width int) int {
	left, _ := footerParts(f, width)
	return min(width, visibleWidth(left))
}

// FooterRightStart returns the first column of the visible right-hand status.
func FooterRightStart(f Footer, width int) int {
	left, right := footerParts(f, width)
	room := width - visibleWidth(left) - 2
	if room <= 0 || right == "" {
		return width
	}
	return width - min(room, visibleWidth(right))
}

func contextChip(f Footer) string {
	auto := ""
	if f.Auto {
		auto = " (auto)"
	}
	chip := "?/?" + auto
	if f.ContextWindow > 0 {
		limit := FormatTokens(f.ContextWindow)
		chip = "?/" + limit + auto
		if f.ContextPercent != nil {
			chip = fmt.Sprintf("%.1f%%/%s%s", *f.ContextPercent, limit, auto)
		}
	}
	return contextRing(f.ContextPercent) + " " + chip
}

// Nerd Font's Material Design circle slices advance in eighths. The numeric
// percentage remains visible when a terminal lacks the glyphs.
func contextRing(percent *float64) string {
	if percent == nil || math.IsNaN(*percent) {
		return "󰋥" // unknown
	}
	p := math.Max(0, math.Min(100, *percent))
	if p == 0 {
		return "󰝦" // outline
	}
	step := int(math.Ceil(p * 8 / 100))
	return string(rune(0xf0a9e + step - 1))
}

func placeFooter(left, right string, width int) string {
	if visibleWidth(left) > width {
		return truncatePlain(left, width)
	}
	const gap = 2
	room := width - visibleWidth(left) - gap
	if room <= 0 {
		return left
	}
	if visibleWidth(right) > room {
		right = truncatePlain(right, room)
	}
	pad := width - visibleWidth(left) - visibleWidth(right)
	if pad < gap {
		pad = gap
	}
	return left + strings.Repeat(" ", pad) + right
}

// paintFooterBar fills the whole status row with the theme's bar colors so the
// pinned line reads as terminal chrome rather than transcript text.
func paintFooterBar(line string, width int, pal theme.Theme) string {
	if pad := width - visibleWidth(line); pad > 0 {
		line += strings.Repeat(" ", pad)
	}
	base := "\x1b[" + pal.FooterFG + "m\x1b[" + pal.FooterBG + "m"
	if pal.FooterFG == "" {
		base = "\x1b[" + pal.FooterBG + "m"
	}
	// Re-apply the bar foreground after every inner reset so chips keep the
	// bar's text color while the background stays filled.
	if pal.FooterFG != "" {
		line = strings.ReplaceAll(line, "\x1b[39m", "\x1b[39m\x1b["+pal.FooterFG+"m")
	}
	return base + line + "\x1b[0m"
}

func dimText(s string) string {
	if s == "" {
		return ""
	}
	return "\x1b[" + theme.Current().Muted + "m" + s + "\x1b[39m"
}

func visibleWidth(s string) int {
	w := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		w += g.Width()
	}
	return w
}

func truncatePlain(s string, width int) string {
	if width <= 0 || s == "" {
		return ""
	}
	if visibleWidth(s) <= width {
		return s
	}
	ellipsis := "..."
	if visibleWidth(ellipsis) >= width {
		return strings.Repeat(".", width)
	}
	limit := width - visibleWidth(ellipsis)
	var b strings.Builder
	used := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		if used+g.Width() > limit {
			break
		}
		b.WriteString(g.Str())
		used += g.Width()
	}
	b.WriteString(ellipsis)
	return b.String()
}
