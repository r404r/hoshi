//go:build linux

package terminal

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/theme"
	"golang.org/x/sys/unix"
)

func TestReadOnlyComposerColorAndResetPTY(t *testing.T) {
	master, slave := openScrollPTY(t)
	e := New(slave, slave)
	p := DefaultBrowserPolicy()
	e.ModalEditing, e.Color, e.BrowserPolicy = true, true, &p
	e.ReadOnlyComposer = "READ ONLY"
	done := make(chan error, 1)
	go func() { done <- e.BrowseTranscript(func(int) string { return "transcript" }) }()
	output := waitForPTYSequence(t, master, "\x1b["+theme.Current().Prompt+"m"+prompt)
	pill := renderCornerPill(CornerBadge{Text: e.ReadOnlyComposer, Persistent: true}, 50, true)
	if !strings.Contains(output, pill) {
		t.Fatalf("missing colored badge in frame: %q", output)
	}
	_, _ = unix.Write(master, []byte("idraft"))
	waitForPTYSequence(t, master, "draft")
	_, _ = unix.Write(master, []byte("\x1bq"))
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not quit")
	}
	if e.readOnlyDraft.plainText() != "draft" {
		t.Fatalf("draft was not retained")
	}
	e.ResetReadOnlyDraft()
	if e.readOnlyDraft.plainText() != "" {
		t.Fatal("draft was not reset")
	}
}
func TestReadOnlyComposerAllowsSlashCommandsPTY(t *testing.T) {
	master, slave := openScrollPTY(t)
	e := New(slave, slave)
	p := DefaultBrowserPolicy()
	e.ModalEditing, e.BrowserPolicy = true, &p
	e.ReadOnlyComposer = "Read-only · fork to edit"
	done := make(chan error, 1)
	go func() { done <- e.BrowseTranscript(func(int) string { return "transcript" }) }()
	waitForPTYSequence(t, master, e.ReadOnlyComposer)
	_, _ = unix.Write(master, []byte("i/model\r"))
	select {
	case err := <-done:
		if err != nil || e.ReaderCommand != "/model" {
			t.Fatalf("slash command = %q, error = %v", e.ReaderCommand, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slash command did not return to dispatcher")
	}
}

func TestReadOnlyComposerModalKeysPTY(t *testing.T) {
	for _, key := range []string{"i", "I", "a", "A", "o", "O"} {
		t.Run(key, func(t *testing.T) {
			master, slave := openScrollPTY(t)
			e := New(slave, slave)
			p := DefaultBrowserPolicy()
			e.ModalEditing, e.BrowserPolicy = true, &p
			e.ReadOnlyComposer = "Read-only · fork to continue"
			e.Suggest = func(string) []Completion { return []Completion{{Value: "/quit", Label: "/quit Quit"}} }
			done := make(chan error, 1)
			go func() { done <- e.BrowseTranscript(func(int) string { return "transcript" }) }()
			waitForPTYSequence(t, master, "Read-only · fork to continue")
			_, _ = unix.Write(master, []byte(key+"hello"))
			waitForPTYSequence(t, master, "hello")
			_, _ = unix.Write(master, []byte("\x7f!\r"))
			waitForPTYSequence(t, master, "hell!")
			deadline := time.Now().Add(2 * time.Second)
			for {
				if toast, ok := e.ActiveToast(); ok && strings.Contains(toast.Text, "Read-only") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("submitting a read-only draft did not show a warning")
				}
				time.Sleep(5 * time.Millisecond)
			}
			select {
			case err := <-done:
				t.Fatalf("submission left reader: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			_, _ = unix.Write(master, []byte("\x1bA again"))
			waitForPTYSequence(t, master, "again")
			_, _ = unix.Write(master, []byte("\x1b qq"))
			select {
			case err := <-done:
				if !errors.Is(err, io.EOF) {
					t.Fatalf("quit: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("reader did not quit")
			}
		})
	}
}
