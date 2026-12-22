//go:build linux

package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"
)

func TestLeaderPTYCommands(t *testing.T) {
	for _, tc := range []struct{ name, keys, want string }{
		{"direct", "  ", "/model"},
		{"back", " d\x7fn", "/tabnew"},
		{"arrows", " \r", "/model"},
		{"model alias", " m", "/model"},
		{"theme", " ut", "/theme"},
		{"theme via legacy group", " vt", "/theme"},
		{"tabs", " \t\t", "/tabs"},
		{"login", " a", "/login"},
		{"web", " w", "/web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			master, slave := openScrollPTY(t)
			if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
				t.Fatal(err)
			}
			e := New(slave, slave)
			policy := DefaultBrowserPolicy()
			e.ModalEditing = true
			e.BrowserPolicy = &policy
			e.Transcript = func(int) string { return "conversation" }
			e.Suggest = func(string) []Completion {
				return []Completion{{Value: "/history ", Label: "/history History"}, {Value: "/session ", Label: "/session Info"}, {Value: "/tabnew ", Label: "/tabnew New tab"}, {Value: "/model ", Label: "/model Model"}, {Value: "/web ", Label: "/web Web chat"}, {Value: "/login ", Label: "/login Sign in"}, {Value: "/quit ", Label: "/quit Quit"}, {Value: "/theme ", Label: "/theme Theme"}, {Value: "/tabs ", Label: "/tabs List tabs"}}
			}
			done := make(chan string, 1)
			go func() { p, err := e.Read(nil, nil, nil); done <- fmt.Sprint(p, " ", err) }()
			waitForPTYSequence(t, master, "conversation")
			if _, err := unix.Write(master, []byte(tc.keys)); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-done:
				if !strings.Contains(got, tc.want) || !strings.HasSuffix(got, "<nil>") {
					t.Fatal(got)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("menu did not execute")
			}
		})
	}
}

func TestLeaderColumnsAlignKeysIconsAndDescriptions(t *testing.T) {
	items := leaderMenu([]Completion{{Value: "/model", Label: "/model Select model"}, {Value: "/history", Label: "/history Search sessions"}}, "", "en")
	if len(items) < 2 {
		t.Fatalf("leader items = %#v", items)
	}
	for _, item := range items {
		marker := strings.Index(item.Label, "+ ")
		if marker >= 0 && ansi.StringWidth(item.Label[:marker]) != 9 {
			t.Fatalf("description column is not aligned: %q", item.Label)
		}
	}
}

func TestLeaderStableKeysAndFallback(t *testing.T) {
	all := []Completion{{Value: "/history", Label: "/history History"}, {Value: "/name", Label: "/name Name"}, {Value: "/rename", Label: "/rename Rename"}}
	full := leaderMenu(all, "d", "en")
	partial := leaderMenu(all[1:], "d", "en")
	for _, c := range partial {
		for _, f := range full {
			if c.Value == f.Value && c.Label != f.Label {
				t.Fatalf("key changed: %q vs %q", c.Label, f.Label)
			}
		}
	}
	groups := leaderMenu(all, "", "en")
	if len(groups) == 0 || !strings.Contains(groups[0].Label, "History") {
		t.Fatal(groups)
	}
}
