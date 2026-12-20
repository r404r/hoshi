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

func runNvim(t *testing.T, lua string) string {
	t.Helper()
	nvim, err := exec.LookPath("nvim")
	if err != nil {
		t.Skip("Neovim unavailable")
	}
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_STATE_HOME", root)
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("XDG_DATA_HOME", root)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	script := filepath.Join(root, "test.lua")
	if err := os.WriteFile(script, []byte(`local hoshi = dofile("export-nvim-theme.lua")
`+lua), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, nvim, "--clean", "--headless", "-l", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nvim: %v: %s", err, out)
	}
	return filepath.Join(root, "hoshi", "themes")
}

func TestNeovimExport(t *testing.T) {
	dir := runNvim(t, `
vim.o.termguicolors = true
vim.cmd("colorscheme blue")
hoshi.export("example")
vim.api.nvim_set_hl(0, "Normal", { fg="#120FFF" })
vim.api.nvim_set_hl(0, "Probe", { fg="#F01200",bold=true })
vim.api.nvim_set_hl(0, "Function", { link="Probe" })
hoshi.export("example")
for _,name in ipairs({"../outside","blue","kanagawa","default","two words",""}) do
 assert(not pcall(hoshi.export,name))
end
`)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	if err := theme.LoadDir(dir); err != nil {
		t.Fatal(err)
	}
	got, ok := theme.Lookup("example")
	if !ok || got.Foreground != "38;2;18;15;255" || got.Background != "" || got.Tool != "1;38;2;240;18;0" || got.FooterBG == "" {
		t.Fatalf("%+v", got)
	}
}

func TestNeovimColorSchemeSync(t *testing.T) {
	dir := runNvim(t, `
local path = vim.env.XDG_CONFIG_HOME .. "/hoshi/themes/nvim.json"
local function exported()
  return vim.json.decode(table.concat(vim.fn.readfile(path))).highlights.Normal.fg
end
vim.api.nvim_set_hl(0,"Normal",{fg="#FFFFFF"})
hoshi.setup()
hoshi.setup()
assert(vim.wait(2000,function() return vim.fn.filereadable(path)==1 end))
assert(exported()=="#FFFFFF")
assert(#vim.api.nvim_get_autocmds({group="HoshiThemeSync",event="ColorScheme"})==1)
vim.cmd("colorscheme blue")
vim.api.nvim_set_hl(0,"Normal",{fg="#112233"})
assert(vim.wait(2000,function() return exported()=="#112233" end))
`)
	if err := theme.LoadDir(dir); err != nil {
		t.Fatal(err)
	}
	if got, ok := theme.Lookup("nvim"); !ok || got.Foreground != "38;2;17;34;51" {
		t.Fatal(got)
	}
}
