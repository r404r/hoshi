package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestNeovimPickerConfigAndSelection(t *testing.T) {
	if _, err := exec.LookPath("nvim"); err != nil {
		t.Skip("Neovim unavailable")
	}
	path := themeFixture(t)
	if err := os.WriteFile(path, []byte(`
vim.api.nvim_set_hl(0, "Normal", { fg="#987654",bg="#123456" })
vim.api.nvim_set_hl(0, "Probe", { fg="#F01200",bold=true })
vim.api.nvim_set_hl(0, "Function", { link="Probe" })
`), 0600); err != nil {
		t.Fatal(err)
	}
	theme.DiscoverNeovim()
	var out strings.Builder
	a := app{lang: "en", prefs: store.Store{Root: t.TempDir(), Enabled: true}, out: &out}
	_, labels, names, _ := a.settingOptions("/theme")
	idx := slices.Index(names, "nvim:blue")
	if idx < 0 || !strings.Contains(labels[idx], "Neovim") || !slices.Contains(names, "blue") {
		t.Fatal(labels)
	}
	a.command("/theme nvim:blue")
	selected := theme.Current()
	prefs, err := a.prefs.RuntimePreferences()
	if err != nil || prefs.Theme != "nvim:blue" || selected.Name != prefs.Theme || selected.Tool != "1;38;2;240;18;0" || selected.Background != "48;2;18;52;86" {
		t.Fatal(err, selected, out.String())
	}
	w := theme.Watcher{Dir: t.TempDir()}
	if w.Refresh() || theme.Current() != selected {
		t.Fatal("unrelated JSON refresh replaced selected Neovim palette")
	}
	theme.Set("default")
	if !(&tabController{}).setTabTheme("nvim:blue") || theme.Current() != selected {
		t.Fatal("host mismatch")
	}
	theme.Set("default")
	r := tabThemeReceiver{}
	r.latest.Store(&tabThemeSnapshot{Version: 1, Name: "nvim:blue", RelativeNumber: true})
	if !r.apply(&a) || theme.Current() != selected || !a.cfg.RelativeNumber {
		t.Fatal("tab mismatch")
	}
	cfg := filepath.Join(t.TempDir(), "global.json")
	if err := os.WriteFile(cfg, []byte(`{"hoshi":{"ui":{"theme":"nvim:blue"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Load(store.Options{ConfigPath: cfg}); err != nil || got.Theme != "nvim:blue" {
		t.Fatal(got.Theme, err)
	}
}

func TestNeovimProjectCannotTriggerImport(t *testing.T) {
	themeFixture(t)
	theme.DiscoverNeovim()
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".pi", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".pi/settings.json", []byte(`{"theme":"nvim:blue","hoshi":{"ui":{"theme":"nvim:blue","language":"ja"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := store.Load(store.Options{})
	if err != nil || cfg.Theme != "default" || cfg.Language != "ja" {
		t.Fatal(cfg.Theme, cfg.Language, err)
	}
}

func TestNeovimFailurePreservesTheme(t *testing.T) {
	themeFixture(t)
	theme.DiscoverNeovim()
	theme.Set("blue")
	var out strings.Builder
	a := app{lang: "en", prefs: store.Store{Root: t.TempDir(), Enabled: true}, out: &out}
	for _, name := range []string{"nvim:missing", "nvim:blue", "nvim:../outside"} {
		out.Reset()
		a.command("/theme " + name)
		if theme.Current() != theme.Blue() || !strings.Contains(out.String(), "Error") {
			t.Fatal(name, out.String())
		}
	}
}
