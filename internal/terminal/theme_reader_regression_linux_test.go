//go:build linux

package terminal

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/theme"
	"golang.org/x/sys/unix"
)

func TestStandaloneFullscreenReaderAppliesThemeWithoutInputPTY(t *testing.T) {
	old := theme.Current()
	defer theme.SetTheme(old)
	theme.Set("default")
	master, slave := openScrollPTY(t)
	e := New(slave, slave)
	p := DefaultBrowserPolicy()
	e.Color, e.InAltScreen, e.LiveTranscript, e.BrowserPolicy = true, true, true, &p
	e.resumeReader = &transcriptView{fullscreenReading: true, row: -1, policy: p}
	var pending atomic.Bool
	applied := make(chan struct{}, 1)
	e.OnThemeTick = func() bool {
		if !pending.Swap(false) {
			return false
		}
		theme.Set("blue")
		applied <- struct{}{}
		return true
	}
	e.Transcript = func(int) string {
		var b strings.Builder
		for i := 0; i < 80; i++ {
			fmt.Fprintf(&b, "reader-line-%03d\n", i)
		}
		return b.String()
	}
	done := make(chan error, 1)
	go func() { done <- e.BrowseTranscript(e.Transcript) }()
	waitForPTYSequence(t, master, "reader-line-")
	pending.Store(true)
	select {
	case <-applied:
	case <-time.After(time.Second):
		t.Error("fullscreen reader did not process pending theme")
	}
	if theme.Current().Name == "blue" {
		waitForPTYSequence(t, master, "\x1b[0;"+theme.Blue().ScrollbarTrackBG+"m")
	}
	_, _ = unix.Write(master, []byte("q"))
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not exit")
	}
}

func TestNormalReaderRepaintsHistoryOnceAfterFrameInvalidation(t *testing.T) {
	_, slave := openScrollPTY(t)
	var out strings.Builder
	e := New(slave, &out)
	policy := DefaultBrowserPolicy()
	e.BrowserPolicy = &policy
	e.InAltScreen, e.ModalEditing = true, true
	e.Transcript = func(int) string {
		return strings.Repeat("older\n", 40) + "question\nanswer\n" + strings.Repeat("newer\n", 80)
	}
	e.TranscriptEntryRow = func(int, int) int { return 41 }

	// The composer handles a theme tick synchronously between reader frames.
	// No input or new transcript rows should be needed to restore the view.
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	var frames []string
	tick := func() error {
		frames = append(frames, out.String())
		out.Reset()
		switch len(frames) {
		case 1:
			out.WriteString("\x1b[2J")
			e.InvalidateFrame()
		case 3:
			stop()
		}
		return nil
	}
	if err := e.browseTranscriptUntil(int(slave.Fd()), nil, ctx.Done(), nil, keyIgnore, tick); err != nil {
		t.Fatal(err)
	}
	if len(frames) != 3 {
		t.Fatalf("got %d composer ticks, want 3", len(frames))
	}
	for i, frame := range frames[:2] {
		if !strings.Contains(frame, "question") || !strings.Contains(frame, "answer") || strings.Contains(frame, "newer") {
			t.Fatalf("frame %d did not show the selected history: %q", i, frame)
		}
	}
	if strings.Contains(frames[2], "question") || strings.Contains(frames[2], "answer") {
		t.Fatal("unchanged rows repainted again on the next tick")
	}
}
