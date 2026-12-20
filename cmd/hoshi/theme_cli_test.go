package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/theme"
)

func themeFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "PI_CODING_AGENT_DIR"} {
		t.Setenv(key, root)
	}
	t.Setenv("NVIM_APPNAME", "nvim")
	dir := filepath.Join(root, "nvim", "lazy", "fixture", "colors")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "blue.lua")
	if err := os.WriteFile(path, []byte("error('fixture')"), 0600); err != nil {
		t.Fatal(err)
	}
	old := theme.Current()
	t.Cleanup(func() {
		theme.SetTheme(old)
		theme.LoadDir(t.TempDir())
		t.Setenv("XDG_DATA_HOME", t.TempDir())
		theme.DiscoverNeovim()
	})
	return path
}

func TestThemeCLIList(t *testing.T) {
	themeFixture(t)
	t.Setenv("PATH", t.TempDir())
	var out strings.Builder
	if run([]string{"theme", "list", "--source", "nvim"}, os.Stdin, &out, &out) != 0 || out.String() != "nvim:blue\tnvim\n" {
		t.Fatal(out.String())
	}
	out.Reset()
	if runTheme([]string{"list"}, &out, &out) != 0 || !strings.Contains(out.String(), "blue\tbuiltin\n") || !strings.Contains(out.String(), "nvim:blue\tnvim\n") {
		t.Fatal(out.String())
	}
	if runTheme([]string{"list", "--source", "other"}, &out, &out) != 2 {
		t.Fatal("bad source accepted")
	}
}

func TestManageNeovimCache(t *testing.T) {
	if _, err := exec.LookPath("nvim"); err != nil {
		t.Skip("Neovim unavailable")
	}
	path := themeFixture(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LocalAppData", t.TempDir())
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "hoshi", "themes", "nvim")
	cached := filepath.Join(dir, "blue.hoshi.json")
	if err := os.WriteFile(path, []byte("vim.api.nvim_set_hl(0,'Normal',{fg='#110011'})"), 0600); err != nil {
		t.Fatal(err)
	}
	invoke := func(want int, args ...string) {
		t.Helper()
		var out strings.Builder
		if got := runTheme(args, &out, &out); got != want {
			t.Fatalf("%v: %d, %s", args, got, out.String())
		}
	}
	invoke(0, "refresh")
	if _, err := os.Stat(cached); !os.IsNotExist(err) {
		t.Fatal("bulk refresh ran unselected plugin")
	}
	invoke(0, "refresh", "nvim:blue")
	unrelated := filepath.Join(dir, "personal.json")
	if err := os.WriteFile(unrelated, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(value string) {
		t.Helper()
		b, err := os.ReadFile(cached)
		if err != nil || !strings.Contains(string(b), value) {
			t.Fatal(value, string(b), err)
		}
	}
	check("#110011")
	if err := os.WriteFile(path, []byte("vim.api.nvim_set_hl(0,'Normal',{fg='#220022'})"), 0600); err != nil {
		t.Fatal(err)
	}
	invoke(0, "refresh")
	check("#220022")
	invoke(1, "clear-cache", "nvim:../personal")
	invoke(1, "refresh", "nvim:missing")
	invoke(2, "clear-cache", "")
	check("#220022")
	invoke(0, "clear-cache", "nvim:blue")
	if _, err := os.Stat(cached); !os.IsNotExist(err) {
		t.Fatal("entry not cleared")
	}
	invoke(0, "refresh", "nvim:blue")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	invoke(0, "refresh")
	if _, err := os.Stat(cached); !os.IsNotExist(err) {
		t.Fatal("orphan not pruned")
	}
	if err := os.WriteFile(cached, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	invoke(0, "clear-cache")
	if _, err := os.Stat(cached); !os.IsNotExist(err) {
		t.Fatal("broken cache not removed")
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("unrelated file removed", err)
	}
}
