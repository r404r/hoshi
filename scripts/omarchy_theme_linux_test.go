package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/theme"
)

func TestOmarchyThemeHook(t *testing.T) {
	for _, tool := range []string{"nvim", "bash", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
	home := t.TempDir()
	cfg := filepath.Join(home, "config with spaces")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("NVIM_APPNAME", "nvim")
	t.Setenv("VIMINIT", "")
	exporter, err := os.ReadFile("export-nvim-theme.lua")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"hoshi/export-nvim-theme.lua": exporter,
		"nvim/init.lua": []byte(`vim.cmd("colorscheme blue")
 vim.api.nvim_set_hl(0,"Normal",{fg="#ABCD00",bg="#000123"})`),
	} {
		path := filepath.Join(cfg, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "hoshi-omarchy-theme", "fixture-theme")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := theme.LoadDir(filepath.Join(cfg, "hoshi", "themes")); err != nil {
		t.Fatal(err)
	}
	if got, ok := theme.Lookup("nvim"); !ok || got.Foreground != "38;2;171;205;0" || got.Background != "48;2;0;1;35" {
		t.Fatal(got)
	}
}
