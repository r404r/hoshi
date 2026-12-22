package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func withTheme(t *testing.T, name string) {
	t.Helper()
	if !theme.Set(name) {
		t.Fatalf("unknown theme %q", name)
	}
	t.Cleanup(func() { theme.Set("default") })
}

func TestThemeSwitchRepaintsToolDiffAndFooter(t *testing.T) {
	toolLine := func() string {
		return formatToolResultStyled(chat.ToolCall{Name: "shell"}, time.Millisecond, chat.ToolOutput{Text: "ok"}, nil, true)
	}
	withTheme(t, "default")
	def := toolLine()
	for _, name := range []string{"blue", "kanagawa"} {
		t.Run(name, func(t *testing.T) {
			withTheme(t, name)
			pal := theme.Current()
			if got := toolLine(); got == def || !strings.Contains(got, "\x1b["+pal.Tool+"m") {
				t.Fatalf("tool line ignored the active theme:\ndefault=%q\n%s=%q", def, name, got)
			}
			if diff := styleFileDiff("+added\n-removed", true); !strings.Contains(diff, pal.DiffAdded) || !strings.Contains(diff, pal.DiffRemoved) {
				t.Fatalf("diff ignored the active theme: %q", diff)
			}
			if bar := terminal.RenderStatusBar(terminal.Footer{Model: "m", Color: true}, 20); pal.FooterBG == "" || !strings.Contains(bar, pal.FooterBG) {
				t.Fatalf("status bar ignored the theme background: %q", bar)
			}
		})
	}
}

func TestThemeLabelsCoverEveryTheme(t *testing.T) {
	a := app{lang: "en"}
	for _, name := range theme.Names() {
		if label := a.themeLabel(name); label == "" {
			t.Fatalf("theme %q has no label", name)
		}
	}
}

func TestThemeCommandFallsBackToDefault(t *testing.T) {
	withTheme(t, "kanagawa")
	var out strings.Builder
	a := app{
		cfg:   store.Settings{Theme: "kanagawa"},
		prefs: store.Store{Root: t.TempDir(), Enabled: true},
		out:   &out,
		lang:  "en",
	}
	a.command("/theme unavailable")
	if got := strings.Join(a.footerLines(120), "\n"); !strings.Contains(got, "theme:default  ") {
		t.Fatalf("wrong fallback footer: %q", got)
	}
	if a.cfg.Theme != "default" || theme.Current() != theme.Default() {
		t.Fatalf("theme command selected %q, active %q", a.cfg.Theme, theme.Current().Name)
	}
	if prefs, err := a.prefs.RuntimePreferences(); err != nil || prefs.Theme != "default" {
		t.Fatalf("saved theme = %q, %v", prefs.Theme, err)
	}
	if !strings.Contains(out.String(), "Color theme: default") {
		t.Fatalf("unexpected command output: %q", out.String())
	}
}

func TestExternalThemeStartupAndPreference(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(dir, "pi"))
	root := filepath.Join(dir, "hoshi")
	if err := os.MkdirAll(filepath.Join(root, "themes"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		"themes/sample.json": `{"name":"sample","highlights":{"Normal":{"fg":"#112233"}}}`,
		"settings.json":      `{"hoshi":{"ui":{"theme":"sample"}}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := theme.Current()
	t.Cleanup(func() { theme.SetTheme(old); theme.LoadDir(t.TempDir()) })
	var out strings.Builder
	run([]string{"--help"}, os.Stdin, &out, &out)
	if !strings.Contains(out.String(), "sample") {
		t.Fatal("external theme missing in help")
	}
	cfg, err := store.Load(store.Options{})
	if err != nil || cfg.Theme != "sample" {
		t.Fatal(cfg.Theme, err)
	}
	a := app{cfg: cfg, prefs: store.Store{Root: t.TempDir(), Enabled: true}, out: &out, lang: "en"}
	a.command("/theme sample")
	prefs, err := a.prefs.RuntimePreferences()
	if err != nil || prefs.Theme != "sample" || theme.Current().Foreground != "38;2;17;34;51" {
		t.Fatal(prefs.Theme, err, theme.Current().Name)
	}
}

func TestFooterShowsActiveTheme(t *testing.T) {
	withTheme(t, "kanagawa")
	a := app{cfg: store.Settings{Theme: "blue"}, session: store.Session{Model: "Qwen"}}
	if got := strings.Join(a.footerLines(120), "\n"); !strings.Contains(got, "theme:kanagawa  Qwen") {
		t.Fatalf("wrong footer: %q", got)
	}
}
