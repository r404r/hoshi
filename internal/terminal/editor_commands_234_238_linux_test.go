//go:build linux

package terminal

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCtrlJAuxiliary(t *testing.T) {
	for _, mod := range []string{"5", "69", "133", "197"} {
		seq := "\x1b[106;" + mod + "u"
		t.Run("ReadText/"+mod, func(t *testing.T) {
			e, _ := withKeys(t, "A"+seq+"B\n")
			parts, err := e.ReadText()
			requireParts(t, parts, err, Part{Text: "AB"})
		})
		t.Run("Completion/"+mod, func(t *testing.T) {
			e, _ := withKeys(t, "/m"+seq+"\n")
			e.Suggest = func(s string) []Completion {
				if s == "/m" {
					return []Completion{{Value: "/model"}}
				}
				return nil
			}
			parts, err := e.Read(nil, nil, nil)
			requireParts(t, parts, err, Part{Text: "/model"})
		})
		t.Run("Search/"+mod, func(t *testing.T) {
			e, _ := withKeys(t, "\x12a"+seq+"b\r!\r")
			e.Remember("abc")
			e.Remember("aaa")
			parts, err := e.Read(nil, nil, nil)
			requireParts(t, parts, err, Part{Text: "abc!"})
		})
	}
}

func TestModalInsertLiteralPTY(t *testing.T) {
	t.Setenv("HOSHI_LF_ENTER", "")
	for _, tc := range []struct{ name, input, want string }{
		{"/settings", "/settings", "/settings"},
		{":settings", ":settings", ":settings"},
		{"/skill:x hi", "/skill:x hi", "/skill:x hi"},
		{"/queue restore", "/queue restore", "/queue restore"},
		{"//help", "//help", "//help"},
		{"CtrlJ", "A\nB", "A\nB"},
		{"LFEnter", "A\nB", "A"},
		{"LFEnterCSI", "A\x1b[106;197uB\nC", "A\nB"},
		{"CtrlJCaps", "A\x1b[106;69uB", "A\nB"},
		{"CtrlJNum", "A\x1b[106;133uB", "A\nB"},
		{"CtrlJBoth", "A\x1b[106;197uB", "A\nB"},
		{"CtrlJEdit", "A\nB\x1b[D\x1b[DX", "AX\nB"},
		{"CtrlJCSI", "A\x1b[106;5uB", "A\nB"},
		{"ShiftEnter", "A\x1b[13;2uB", "A\nB"},
		{"ShiftEnterNumLock", "A\x1b[13;130uB", "A\nB"},
		{"ShiftEnterCapsLock", "A\x1b[13;66uB", "A\nB"},
		{"ShiftEnterBothLocks", "A\x1b[13;194uB", "A\nB"},
		{"ShiftEnterXterm", "A\x1b[27;2;13~B", "A\nB"},
	} {
		for _, busy := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/busy=%t", tc.name, busy), func(t *testing.T) {
				if tc.name == "LFEnter" || tc.name == "LFEnterCSI" {
					t.Setenv("HOSHI_LF_ENTER", "1")
				}
				master, slave := openScrollPTY(t)
				e := New(slave, slave)
				policy := DefaultBrowserPolicy()
				e.ModalEditing, e.BrowserPolicy = true, &policy
				e.InAltScreen, e.ComposerRows = true, 1
				e.Transcript = func(int) string { return "conversation" }
				e.Suggest = func(s string) []Completion { t.Errorf("unexpected suggestions for %q", s); return nil }
				e.IsTransientCommand = func(s string) bool { t.Errorf("unexpected command check for %q", s); return true }
				got := make(chan string, 1)
				done := make(chan error, 1)
				stop := make(chan struct{})
				if busy {
					e.BusyQueue = func(parts []Part, followUp bool) {
						if followUp {
							t.Error("Enter queued a follow-up")
						}
						got <- parts[0].Text
					}
					e.BusyCommand = func(command string) { t.Errorf("unexpected command %q", command); got <- "" }
					e.BusyRestore = func() []Part { t.Error("unexpected restore"); got <- ""; return nil }
					go func() {
						var saved []Part
						done <- e.WatchBusyBrowser(context.Background(), stop, nil, nil, nil, nil, &saved, func() func() { return func() {} })
					}()
				} else {
					go func() {
						parts, err := e.Read(nil, nil, nil)
						if len(parts) == 1 {
							got <- parts[0].Text
						}
						done <- err
					}()
				}
				stopReader := sync.OnceFunc(func() { close(stop) })
				defer stopReader()
				waitForPTYSequence(t, master, "conversation")
				if _, err := unix.Write(master, []byte("i"+tc.input+"\r")); err != nil {
					t.Fatal(err)
				}
				select {
				case text := <-got:
					if text != tc.want {
						t.Fatalf("submitted %q", text)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("prompt was not submitted")
				}
				if busy {
					stopReader()
				}
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("editor did not stop")
				}
			})
		}
	}
}

func TestIssue238ComposerButtonKeepsSelectionPTY(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprint("busy=", busy), func(t *testing.T) {
			master, slave := openScrollPTY(t)
			if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
				t.Fatal(err)
			}
			e := New(slave, slave)
			e.InAltScreen, e.ComposerRows = true, 1
			e.Transcript = func(int) string { return "conversation" }
			copied := make(chan string, 1)
			e.TranscriptCopy = func(s string) error { copied <- s; return nil }
			got := make(chan string, 1)
			done := make(chan error, 1)
			stop := make(chan struct{})
			if busy {
				e.BusyQueue = func(parts []Part, _ bool) {
					if len(parts) == 1 {
						got <- parts[0].Text
					}
				}
				go func() {
					var saved []Part
					done <- e.WatchBusyBrowser(context.Background(), stop, nil, nil, nil, nil, &saved, func() func() { return func() {} })
				}()
			} else {
				go func() {
					parts, err := e.Read(nil, nil, nil)
					if len(parts) == 1 {
						got <- parts[0].Text
					}
					done <- err
				}()
			}
			stopReader := sync.OnceFunc(func() { close(stop) })
			defer stopReader()
			waitForPTYSequence(t, master, "› ")
			// Select a wide character. Clicking the removed composer control area
			// must not change selection or insert terminal escape sequences.
			if _, err := unix.Write(master, []byte("ab界\x1b[1;2D\x1b[<0;75;24M\x1b[<0;75;24m")); err != nil {
				t.Fatal(err)
			}
			if _, err := unix.Write(master, []byte("\x1bc")); err != nil {
				t.Fatal(err)
			}
			select {
			case text := <-copied:
				if text != "界" {
					t.Fatalf("copied %q", text)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("selection lost after button clicks")
			}
			// An unsupported escape sequence also leaves the selection intact.
			if _, err := unix.Write(master, []byte("\x1b[99~!\x01\x06\x05\r")); err != nil {
				t.Fatal(err)
			}
			select {
			case text := <-got:
				if text != "ab!" {
					t.Fatalf("draft = %q", text)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("draft not submitted")
			}
			stopReader()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("editor did not stop")
			}
			if e.composerExpanded {
				t.Fatal("restore button left composer expanded")
			}
		})
	}
}
