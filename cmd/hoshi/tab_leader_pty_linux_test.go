//go:build linux

package main

import (
	"image/color"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cvt "charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
	"slices"
)

func TestTabLeaderMenuPTY(t *testing.T) {
	var requests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		draftPTYReply(w, "leader-fixture-reply")
	}))
	defer backend.Close()
	p := newDraftTabPTY(t, backend.URL)
	p.start()
	p.waitText("›")

	// Compare the terminal cells occupied by each card, excluding the content
	// behind it. An unavailable row keeps the same slot and visible width.
	card := func(screen string) string {
		t.Helper()
		lines := strings.Split(ansi.Strip(screen), "\n")
		for i, line := range lines {
			before, title, found := strings.Cut(line, "╭")
			if !found || !strings.Contains(title, "SPC") {
				continue
			}
			left := ansi.StringWidth(before)
			var rows []string
			for _, row := range lines[i:] {
				part := ansi.Cut(row, left, 120)
				rows = append(rows, strings.ReplaceAll(part, "×", " "))
				if strings.HasPrefix(part, "╰") {
					return strings.Join(rows, "\n")
				}
			}
		}
		t.Fatalf("missing leader card: %s", screen)
		return ""
	}

	waitCard := func(text string) string {
		return p.waitScreen(text+" complete card", func(s string) bool {
			return strings.Contains(s, text) && strings.Contains(s, "╰")
		})
	}
	p.keys("Space")
	mainCard := card(waitCard("Resume a different session"))
	p.keys("b")
	mainBranches := card(waitCard("SPC b · Commands"))
	p.keys("Escape")
	p.waitText("SPC · Commands")
	p.keys("Tab")
	p.waitText("SPC Tab · Commands")
	p.keys("n")
	p.waitScreen("blank tab", func(s string) bool {
		return strings.Contains(s, "New") && strings.Contains(s, "›") && !strings.Contains(s, "SPC")
	})

	sessions := p.sessionPaths()
	refs, worktrees := p.refs(), p.worktrees()
	p.keys("i")
	p.typeText("leader-draft-text")
	p.keys("Escape")
	p.waitText("leader-draft-text")
	p.keys("Space")
	draftCard := waitCard("×  r")
	if got := card(draftCard); got != mainCard {
		t.Fatalf("draft menu differs from ordinary menu:\n%s\nwant:\n%s", got, mainCard)
	}
	capture := p.mustRun("capture-pane", "-p", "-e", "-N")
	term := cvt.NewEmulator(120, 36)
	_, _ = term.Write([]byte("\x1b[?7l" + strings.ReplaceAll(strings.TrimSuffix(capture, "\n"), "\n", "\r\n")))
	colorFor := func(text string) color.Color {
		t.Helper()
		for y, row := range strings.Split(ansi.Strip(capture), "\n") {
			if before, _, found := strings.Cut(row, text); found {
				if cell := term.CellAt(ansi.StringWidth(before), y); cell != nil && cell.Style.Fg != nil {
					return cell.Style.Fg
				}
			}
		}
		t.Fatalf("no foreground color for %q", text)
		return nil
	}
	if got := colorFor("×  r"); got != ansi.BrightBlack || colorFor("Open a new tab") == got {
		t.Fatalf("disabled row has foreground %v, want gray distinct from enabled commands", got)
	}

	// The direct key and Enter on a selected disabled row both leave the
	// menu open. Moving the selection afterwards confirms input was handled.
	p.keys("r", "b")
	branches := waitCard("SPC b · Commands")
	if got := card(branches); got != mainBranches {
		t.Fatalf("draft branches differ from ordinary branches:\n%s\nwant:\n%s", got, mainBranches)
	}
	p.keys("t", "Enter", "Down")
	p.waitText("›×  f")
	p.keys("Escape")
	p.waitText("SPC · Commands")
	p.keys("Tab")
	p.waitText("×  D")
	// Check the model before the list replaces the entire terminal body.
	p.keys("D")
	p.waitText("draft-fixture")
	p.keys("Tab")
	p.waitScreen("tab list opened by Space Tab Tab", func(s string) bool {
		return strings.Contains(s, "Main [open]") && strings.Contains(s, "New [open]") && !strings.Contains(s, "SPC Tab")
	})
	p.keys("Escape")
	p.waitScreen("tab list dismissed", func(s string) bool {
		return !strings.Contains(s, "Main [open]") && strings.Contains(s, "leader-draft-text")
	})

	for _, step := range []struct{ key, want string }{
		{"f", "›"}, {"l", "leader-draft-text"},
		{"[", "›"}, {"]", "leader-draft-text"},
	} {
		p.keys("Space", "Tab", step.key)
		p.waitScreen("tab navigation "+step.key, func(s string) bool {
			return strings.Contains(s, step.want) && (step.want != "›" || !strings.Contains(s, "leader-draft-text"))
		})
	}

	p.keys("Space", "u")
	p.waitText("SPC u · Commands")
	p.keys("t")
	p.waitText("Color theme · default")
	p.typeText("blue")
	p.keys("Enter")
	p.waitText("Color theme: blue")
	p.keys("Enter")
	p.waitText("leader-draft-text")
	if got := p.sessionPaths(); !slices.Equal(got, sessions) {
		t.Fatalf("menu commands changed blank tab sessions: %v -> %v", sessions, got)
	}
	if files, err := filepath.Glob(filepath.Join(p.work, "hoshi-*.html")); err != nil || len(files) != 0 {
		t.Fatalf("draft exported a session: %v, %v", files, err)
	}
	if requests.Load() != 0 || p.refs() != refs || p.worktrees() != worktrees {
		t.Fatal("menu interaction submitted a prompt or materialized the draft")
	}

	p.keys("M-Left")
	p.waitScreen("blue theme synchronized to ordinary tab", func(s string) bool {
		capture := p.mustRun("capture-pane", "-p", "-e")
		return strings.Contains(s, "›") && (strings.Contains(capture, "48;2;0;35;125") || strings.Contains(capture, "48;2;0;95;175"))
	})
	p.keys("Space", "u", "t")
	p.waitText("Color theme · blue")
	p.keys("Escape")
	p.waitText("SPC · Commands")
	p.keys("Escape")
	p.keys("i")
	p.typeText("ordinary-menu-probe")
	p.keys("Enter")
	p.waitText("leader-fixture-reply")
	p.keys("Space", "c", "s")
	p.waitText("ordinary-menu-probe")
	if requests.Load() != 1 {
		t.Fatalf("expected one prompt from the normal tab, got %d", requests.Load())
	}
}
