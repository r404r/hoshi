package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNeovimThemePickerPTY(t *testing.T) {
	if _, err := exec.LookPath("nvim"); err != nil {
		t.Skip("Neovim unavailable")
	}
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	p := newDraftTabPTY(t, backend.URL)
	dir := filepath.Join(p.dir, "home", ".local", "share", "nvim", "lazy", "fixture", "colors")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p.write(filepath.Join(dir, "sunrise.lua"), `
 vim.fn.writefile({"import"},vim.env.HOME.."/imports","a")
 vim.api.nvim_set_hl(0,"Normal",{fg="#EEEEEE",bg="#125634"})
 vim.api.nvim_set_hl(0,"NormalFloat",{bg="#125634"})
 `)
	p.start()
	p.waitText("›")
	selectSunrise := func() {
		p.keys("Space", "u", "t")
		p.waitText("Color theme · default")
		p.typeText("sunrise")
		p.waitText("nvim:sunrise")
	}
	selectSunrise()
	p.keys("Escape")
	p.waitScreen("cancel keeps default footer", func(screen string) bool {
		return strings.Contains(screen, "›") && !strings.Contains(screen, "nvim:sunrise") && hasFooterTheme(screen, "default")
	})
	p.restart()
	p.waitText("›")
	selectSunrise()
	marker := filepath.Join(p.dir, "home", "imports")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("selector executed a plugin before confirmation")
	}
	p.keys("Enter")
	// Older versions leave the confirmation open; newer ones return to NORMAL.
	if screen := p.waitText("Color theme: nvim:sunrise"); !strings.Contains(screen, "›") {
		p.keys("Enter")
	}
	check := func() {
		p.waitScreen("imported RGB", func(screen string) bool {
			return strings.Contains(screen, "›") && hasFooterTheme(screen, "nvim:sunrise") &&
				strings.Contains(p.mustRun("capture-pane", "-pe"), "48;2;18;86;52")
		})
	}
	check()
	p.restart()
	check()
	if b, err := os.ReadFile(marker); err != nil || string(b) != "import\n" {
		t.Fatalf("expected a single import, got %q, %v", b, err)
	}
}
