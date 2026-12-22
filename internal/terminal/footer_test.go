package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestFormatTokensMatchesPi(t *testing.T) {
	cases := []struct {
		n    int
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1.0k"},
		{1500, "1.5k"},
		{9999, "10.0k"},
		{10000, "10k"},
		{10500, "11k"},
		{272000, "272k"},
		{14000, "14k"},
		{1400, "1.4k"},
		{999999, "1000k"},
		{1_000_000, "1.0M"},
		{4_000_000, "4.0M"},
		{10_000_000, "10M"},
	}
	for _, tc := range cases {
		if got := FormatTokens(tc.n); got != tc.want {
			t.Errorf("FormatTokens(%d)=%q, want %q", tc.n, got, tc.want)
		}
	}
}

func TestFooterPinsStatsLeftAndModelRight(t *testing.T) {
	hit := 10.3
	cost := 0.076
	percent := 9.7
	lines := RenderFooter(Footer{
		Path:           "/private/tmp/pi",
		Provider:       "openai-codex",
		Model:          "mlx-community/Qwen4-35B",
		Thinking:       "high",
		Harness:        "readonly",
		Input:          14000,
		Output:         206,
		CacheRead:      1400,
		CacheHit:       &hit,
		Cost:           &cost,
		ContextPercent: &percent,
		ContextWindow:  272000,
		Auto:           true,
		Color:          false,
		SessionTokens:  32000,
		Elapsed:        2300 * time.Millisecond,
		LastOutput:     230,
	}, 140)
	if len(lines) != 2 || lines[0] != "/private/tmp/pi" {
		t.Fatalf("path line: %#v", lines)
	}
	left := contextRing(&percent) + " 9.7%/272k (auto) ↓230 2.3s 100t/s $0.076"
	right := "Qwen4-35B • high • readonly"
	if !strings.HasPrefix(lines[1], left) || !strings.HasSuffix(lines[1], right) {
		t.Fatalf("stats line:\n%q", lines[1])
	}
	if strings.TrimSpace(lines[1][len(left):len(lines[1])-len(right)]) != "" {
		t.Fatalf("model is not right aligned: %q", lines[1])
	}
	if got := visibleWidth(lines[1]); got != 140 {
		t.Fatalf("width %d, want 140: %q", got, lines[1])
	}
}

func TestContextRingProgress(t *testing.T) {
	for _, tc := range []struct {
		percent float64
		want    rune
	}{
		{-1, 0xf0766}, {0, 0xf0766}, {1, 0xf0a9e}, {12.5, 0xf0a9e},
		{12.6, 0xf0a9f}, {50, 0xf0aa1}, {99, 0xf0aa5}, {100, 0xf0aa5}, {120, 0xf0aa5},
	} {
		if got := contextRing(&tc.percent); got != string(tc.want) {
			t.Errorf("contextRing(%v) = %q, want %q", tc.percent, got, string(tc.want))
		}
	}
	if got := contextRing(nil); got != "󰋥" {
		t.Fatalf("unknown context = %q", got)
	}
}

func TestFooterContextWarningColors(t *testing.T) {
	for _, tc := range []struct {
		percent float64
		color   string
	}{{70, ""}, {70.1, "33"}, {90, "33"}, {90.1, "31"}} {
		lines := RenderFooter(Footer{Path: "~/src", Model: "m", ContextPercent: &tc.percent, ContextWindow: 1000, Color: true}, 60)
		if tc.color == "" {
			if strings.Contains(lines[1], "\x1b[31m") || strings.Contains(lines[1], "\x1b[33m") {
				t.Fatalf("unexpected warning at %.1f%%: %q", tc.percent, lines[1])
			}
		} else if !strings.Contains(lines[1], "\x1b["+tc.color+"m"+contextRing(&tc.percent)+" "+fmt.Sprintf("%.1f%%", tc.percent)) {
			t.Fatalf("missing warning at %.1f%%: %q", tc.percent, lines[1])
		}
	}
	narrow := RenderFooter(Footer{Path: "somewhere", Model: "a-very-long-model-name", Thinking: "high"}, 24)
	if len([]rune(narrow[0])) > 24 || len([]rune(narrow[1])) > 24 {
		t.Fatalf("overflow: %#v", narrow)
	}
}

func TestRenderHeaderAlignsTitleLeftAndWorkspaceRight(t *testing.T) {
	line := RenderHeader("✦ hoshi", "~/development/hoshi (main) • 未命名", 60, false)
	if !strings.HasPrefix(line, "✦ hoshi") || !strings.HasSuffix(line, "~/development/hoshi (main) • 未命名") {
		t.Fatalf("header = %q", line)
	}
	if got := visibleWidth(line); got != 60 {
		t.Fatalf("visibleWidth = %d, want 60: %q", got, line)
	}
}

func TestChatOnlyStatusBarKeepsUsageWithoutThinkingBadge(t *testing.T) {
	got := RenderStatusBar(Footer{Model: "qwen3:4b", Thinking: "off", ToolsOff: true, Style: "chat-only", Input: 200, ContextWindow: 8192, Color: true}, 120)
	if !strings.Contains(got, "?/8.2k") || !strings.Contains(got, "qwen3:4b • off") || strings.Contains(got, "no-tools") || strings.Contains(got, "brief") || !strings.Contains(got, "\x1b[90m") {
		t.Fatalf("unexpected chat-only status bar: %q", got)
	}
}

func TestRenderStatusBarUsesDynamicRightStatusInsteadOfModel(t *testing.T) {
	got := RenderStatusBar(Footer{Model: "model-name", Provider: "provider", Thinking: "high", StatusRight: "↑ 浏览历史 · 下方还有 42 行", ContextWindow: 32000, Color: false}, 96)
	if !strings.Contains(got, "↑ 浏览历史 · 下方还有 42 行") || strings.Contains(got, "model-name") || strings.Contains(got, "provider") || strings.Contains(got, "thinking") {
		t.Fatalf("dynamic status did not replace model slot: %q", got)
	}
}

func TestNarrowStatusBarPreservesModelAndContext(t *testing.T) {
	percent := 91.0
	for _, width := range []int{20, 30, 40, 50} {
		bar := RenderStatusBar(Footer{Model: "org/模型", Thinking: "high", Input: 100, ContextWindow: 32000, ContextPercent: &percent, SessionTokens: 12000, Elapsed: time.Second, Color: true}, width)
		if visibleWidth(stripTerminalControls(bar)) > width {
			t.Fatalf("width %d overflow: %q", width, bar)
		}
		if width >= 40 && !strings.Contains(bar, "模型 • high") {
			t.Fatalf("width %d lost model: %q", width, bar)
		}
	}
}

func TestRenderStatusBarOmitsStyleBadge(t *testing.T) {
	bar := RenderStatusBar(Footer{
		Provider:      "openai",
		Model:         "qwen3:4b",
		Thinking:      "off",
		ContextWindow: 32000,
		Style:         "brief",
	}, 96)
	if strings.Contains(bar, "brief") || strings.Contains(bar, "openai") || !strings.Contains(bar, "qwen3:4b • off") {
		t.Fatalf("expected compact model and thinking mode: %q", bar)
	}
}

func TestFooterThemeUsesOnlySpareCells(t *testing.T) {
	old := theme.Current()
	t.Cleanup(func() { theme.SetTheme(old) })
	pal := theme.Blue()
	pal.Name = "nvim:retro-82"
	theme.SetTheme(pal)
	cost, pct := 0.076, 92.0
	f := Footer{Model: "Qwen", Thinking: "auto", Harness: "readonly", ContextPercent: &pct, ContextWindow: 128000,
		LastOutput: 230, Elapsed: 2300 * time.Millisecond, Cost: &cost}
	show := f
	show.ShowTheme = true
	left := contextRing(&pct) + " 92.0%/128k ↓230 2.3s 100t/s $0.076"
	const label, right = "theme:nvim:retro-82  ", "Qwen • auto • readonly"
	fit := visibleWidth(left + "  " + label + right)
	for _, w := range []int{fit + 1, fit, fit - 1, 40, 12, fit + 1} {
		want := RenderStatusBar(f, w)
		if w >= fit {
			want = left + strings.Repeat(" ", 2+w-fit) + label + right
		}
		got := RenderStatusBar(show, w)
		if got != want {
			t.Errorf("width %d: got %q, want %q", w, got, want)
		}
		if FooterStatsWidth(show, w) != FooterStatsWidth(f, w) || FooterRightStart(show, w) != FooterRightStart(f, w) {
			t.Errorf("theme changed click boundaries at %d", w)
		}
		t.Logf("%d: %s", w, got)
	}
	show.Color = true
	if got := RenderStatusBar(show, fit); !strings.Contains(got, "\x1b["+pal.Error+"m"+contextChip(show)) ||
		!strings.Contains(got, pal.FooterBG) || ansi.Strip(got) != left+"  "+label+right {
		t.Errorf("colored alert: %q", got)
	}
	pal.Name = strings.Repeat("a", 64)
	theme.SetTheme(pal)
	show.Color = false
	if got := RenderStatusBar(show, 100); got != RenderStatusBar(f, 100) {
		t.Errorf("long name not hidden: %q", got)
	}
}

func TestFooterThemeYieldsToOverrides(t *testing.T) {
	for _, f := range []Footer{{StatusRight: "browse"}, {ReadingProgress: "51%"}, {ReadingProgress: strings.Repeat("x", 121)}} {
		want := RenderStatusBar(f, 120)
		f.ShowTheme = true
		if got := RenderStatusBar(f, 120); got != want {
			t.Errorf("override changed: got %q, want %q", got, want)
		}
	}
}
