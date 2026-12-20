package theme

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func testPlugin(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("nvim"); err != nil {
		t.Skip("Neovim unavailable")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	// os.UserCacheDir uses HOME on macOS and LocalAppData on Windows.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LocalAppData", t.TempDir())
	root := filepath.Join(t.TempDir(), "some plugin")
	for _, dir := range []string{"colors", "lua"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "colors", "fixture.vim"), []byte("lua require('uat')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestNeovimImportEnvironment(t *testing.T) {
	root := testPlugin(t)
	t.Setenv("HOSHI_TAB_TOKEN", "fixture")
	t.Setenv("HOSHI_TAB_ID", "42")
	t.Setenv("HOSHI_TEST_PUBLIC", "visible")
	script := `assert(vim.env.HOSHI_TAB_TOKEN == nil and vim.env.HOSHI_TAB_ID == nil)
assert(vim.env.HOSHI_TEST_PUBLIC == "visible")
vim.api.nvim_set_hl(0, "Normal", {fg="#123456"})`
	if err := os.WriteFile(filepath.Join(root, "lua", "uat.lua"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	pal, err := loadNeovim(root, "nvim:fixture", true)
	if err != nil || pal.Foreground != "38;2;18;52;86" {
		t.Fatal(err, pal.Foreground)
	}
}

func TestNeovimCacheHitAndInvalidation(t *testing.T) {
	root := testPlugin(t)
	module := filepath.Join(root, "lua", "uat.lua")
	write := func(color string) {
		t.Helper()
		if err := os.WriteFile(module, []byte("vim.api.nvim_set_hl(0,'Normal',{fg='#"+color+"'})"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("ABCDEF")
	const name = "nvim:fixture"
	first, err := loadNeovim(root, name, false)
	if err != nil || first.Foreground != "38;2;171;205;239" {
		t.Fatal(err, first.Foreground)
	}
	dir, err := cacheDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture"+cacheSuffix)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("without-editor", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if pal, err := loadNeovim(root, name, false); err != nil || pal != first {
			t.Fatal("missed cache", err)
		}
		if _, err := loadNeovim(root, name, true); err == nil {
			t.Fatal("force should need nvim")
		}
		write("123456")
		if _, err := loadNeovim(root, name, false); err == nil {
			t.Fatal("used stale cache")
		}
	})
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Fatal("failed import clobbered good cache")
	}
	next, err := loadNeovim(root, name, false)
	if err != nil || next.Foreground != "38;2;18;52;86" {
		t.Fatal(next.Foreground, err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := loadNeovim(root, name, false); err != nil || got != next {
		t.Fatal("failed to recover cache", err)
	}
}

func TestNeovimVariantRequiresBaseInitialization(t *testing.T) {
	root := testPlugin(t)
	for file, script := range map[string]string{
		"probe.vim": "let g:probe_ready = 1",
		"probe-light.lua": `assert(vim.g.probe_ready==1)
 vim.api.nvim_set_hl(0,"Normal",{fg="#123456",bg="#FFFFFF"})`,
	} {
		if err := os.WriteFile(filepath.Join(root, "colors", file), []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pal, err := loadNeovim(root, "nvim:probe-light", false)
	if err != nil || pal.Background != "48;2;255;255;255" || pal.Foreground != "38;2;18;52;86" {
		t.Fatal(err, pal)
	}
}

func TestNeovimThemeDependencyCache(t *testing.T) {
	root := testPlugin(t)
	data := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("NVIM_APPNAME", "nvim")
	dir := filepath.Join(data, "nvim", "lazy", "dep-plugin")
	for _, sub := range []string{"colors", "lua/dep"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "colors", "dep.lua"), []byte("error('do not execute dependency scheme')"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "lua", "uat.lua"), []byte("require('dep')"), 0600); err != nil {
		t.Fatal(err)
	}
	DiscoverNeovim()
	t.Cleanup(func() { mu.Lock(); neovimRoots = nil; mu.Unlock() })
	for _, rgb := range []string{"010203", "030201"} {
		if err := os.WriteFile(filepath.Join(dir, "lua", "dep", "init.lua"), []byte("vim.api.nvim_set_hl(0,'Normal',{fg='#"+rgb+"'})"), 0600); err != nil {
			t.Fatal(err)
		}
		pal, err := loadNeovim(root, "nvim:fixture", false)
		if err != nil || pal.Foreground != colorSGR("#"+rgb, false) {
			t.Fatal(err, pal)
		}
	}
}
