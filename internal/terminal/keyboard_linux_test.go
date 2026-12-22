package terminal

import (
	"context"

	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/kkp"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func TestLockedShiftAuxiliary(t *testing.T) {
	for _, seq := range []string{"\x1b[13;66u", "\x1b[13;130u", "\x1b[13;194u"} {
		e, _ := withKeys(t, "A"+seq+"B\r")
		parts, err := e.ReadText()
		requireParts(t, parts, err, Part{Text: "AB"})
	}
}

func TestKKPKeys(t *testing.T) {
	for _, tc := range []struct {
		seq  string
		want key
	}{
		{"13;3", keyFollowUp}, {"27", 27},
		{"99;5", 3}, {"99;197", 3}, {"27;193", 27}, {"13;195", keyFollowUp}, {"13;197", keyCtrlEnter},
		{"97;5", 1}, {"114;5", 18}, {"118;3", keyBrowse}, {"13;193", 13}, {"106;197", keyNewline}, {"13;194", keyNewline},
	} {
		e, _ := withKeys(t, "\x1b["+tc.seq+"u")
		e.input.keyboard = kkp.New(io.Discard)
		e.input.keyboard.Start()
		e.input.keyboard.Translate("\x1b[?0u")
		e.input.keyboard.Translate("\x1b[?1u")
		defer e.input.keyboard.Stop()
		k, _, err := e.input.nextForPrompt(true)
		if err != nil || k != tc.want {
			t.Errorf("%s: %v %v want %v", tc.seq, k, err, tc.want)
		}
	}
}

func TestKKPInteractivePTY(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprint("busy=", busy), func(t *testing.T) {
			master, slave := openScrollPTY(t)
			e := New(slave, slave)
			e.InAltScreen = true
			e.input.keyboard = kkp.New(slave)
			e.Transcript = func(int) string { return "body" }
			submitted := make(chan string, 4)
			done := make(chan error, 1)
			stop := make(chan struct{})
			pause := make(chan BusyPause)
			finish := sync.OnceFunc(func() { close(stop) })
			defer finish()
			e.BusyQueue = func(parts []Part, follow bool) {
				if follow {
					t.Error("unexpected follow-up")
				}
				submitted <- parts[0].Text
			}
			go func() {
				if busy {
					var draft []Part
					done <- e.WatchBusyBrowser(context.Background(), stop, pause, nil, nil, nil, &draft, func() func() { return func() {} })
					return
				}
				parts, err := e.Read(nil, nil, nil)
				if len(parts) == 1 {
					submitted <- parts[0].Text
				}
				done <- err
			}()
			send := func(s string) {
				if _, err := unix.Write(master, []byte(s)); err != nil {
					t.Fatal(err)
				}
			}
			negotiate := func() {
				waitForPTYSequence(t, master, "\x1b[?u")
				send("A\x1b[")
				time.Sleep(10 * time.Millisecond)
				send("?0u")
				waitForPTYSequence(t, master, "\x1b[>1u\x1b[?u")
				send("\x1b[?1u\x1b[13;2uB\x1b[106;5uC")
			}
			negotiate()
			select {
			case got := <-submitted:
				t.Fatalf("early: %q", got)
			case <-time.After(100 * time.Millisecond):
			}
			want := "A\nB\nC"
			if busy {
				transfer := func(p bool) {
					ack := make(chan struct{})
					select {
					case pause <- BusyPause{Paused: p, Ack: ack}:
					case <-time.After(time.Second):
						t.Fatal("pause blocked")
					}
					select {
					case <-ack:
					case <-time.After(time.Second):
						t.Fatal("no ack")
					}
				}
				transfer(true)
				waitForPTYSequence(t, master, "\x1b[<1u")
				transfer(false)
				negotiate()
				want += want
			}
			send("\r")
			select {
			case got := <-submitted:
				if got != want {
					t.Fatalf("got %q want %q", got, want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no submit")
			}
			finish()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("reader blocked")
			}
			if len(submitted) != 0 {
				t.Fatal("extra submit")
			}
			waitForPTYSequence(t, master, "\x1b[<1u")
		})
	}
}

func TestKKPLateReplyPTY(t *testing.T) {
	t.Run("CSI", func(t *testing.T) { lateReply(t, "[", "?1", 230*time.Millisecond) })
	t.Run("ESC", func(t *testing.T) { lateReply(t, "", "[?1", 100*time.Millisecond) })
}
func lateReply(t *testing.T, first, second string, delay time.Duration) {
	master, slave := openScrollPTY(t)
	e := New(slave, slave)
	e.input.keyboard = kkp.New(slave)
	done := make(chan string, 1)
	go func() {
		parts, err := e.Read(nil, nil, nil)
		if err == nil && len(parts) == 1 {
			done <- parts[0].Text
		} else {
			done <- "error"
		}
	}()
	waitForPTYSequence(t, master, "\x1b[?u")
	write := func(s string) {
		if _, err := unix.Write(master, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	write("A\x1b[?0u")
	waitForPTYSequence(t, master, "\x1b[>1u\x1b[?u")
	waitForPTYSequence(t, master, "\x1b[<1u")
	write("B\x1b" + first)
	time.Sleep(delay)
	write(second)
	time.Sleep(delay)
	write("uC\r")
	select {
	case got := <-done:
		if got != "ABC" {
			t.Fatalf("draft=%q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stuck")
	}
}

func TestKKPCancelPTY(t *testing.T) {
	master, slave := openScrollPTY(t)
	e := New(slave, slave)
	e.input.keyboard = kkp.New(slave)
	done := make(chan string, 1)
	go func() {
		parts, err := e.Read(nil, nil, nil)
		if err != nil || len(parts) != 1 {
			done <- "error"
			return
		}
		done <- parts[0].Text
	}()
	waitForPTYSequence(t, master, "\x1b[?u")
	if _, err := unix.Write(master, []byte("\x1b[?0u")); err != nil {
		t.Fatal(err)
	}
	waitForPTYSequence(t, master, "\x1b[>1u\x1b[?u")
	if _, err := unix.Write(master, []byte("\x1b[?1uA\x1b[99;5uB\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got != "B" {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("Ctrl+C lost")
	}
	waitForPTYSequence(t, master, "\x1b[<1u")
}

func TestKKPMismatch(t *testing.T) {
	e, _ := withKeys(t, "\x1b[?1X\r")
	e.input.keyboard = kkp.New(io.Discard)
	e.input.keyboard.Start()
	defer e.input.keyboard.Stop()
	for _, want := range "\x1b[?1X\r" {
		k, text, err := e.input.next()
		if err != nil || (k == keyText && text != string(want)) || (k != keyText && k != key(want)) {
			t.Fatalf("want %q got %v %q %v", want, k, text, err)
		}
	}
}

func TestKKPEscDeadline(t *testing.T) {
	master, slave := openScrollPTY(t)
	state, err := term.MakeRaw(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	defer term.Restore(int(slave.Fd()), state)
	e := New(slave, slave)
	in := &e.input
	in.fd = int(slave.Fd())
	in.keyboard = kkp.New(io.Discard)
	in.keyboard.Start()
	defer in.keyboard.Stop()
	for _, waiting := range []bool{true, false} {
		if !waiting {
			in.keyboard.Stop()
		}
		if _, err := unix.Write(master, []byte{27}); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		k, _, err := in.next()
		elapsed := time.Since(start)
		if err != nil || k != 27 || elapsed > 400*time.Millisecond || waiting != (elapsed > 130*time.Millisecond) {
			t.Fatalf("waiting=%v key=%v err=%v elapsed=%v", waiting, k, err, elapsed)
		}
	}
}

func TestBufferedCancel(t *testing.T) {
	const packet = "\x1b[?1u\x1b[99;5u"
	e, _ := withKeys(t, packet)
	s := kkp.New(io.Discard)
	e.input.keyboard = s
	s.Start()
	defer s.Stop()
	s.Translate("\x1b[?0u")
	// Buffer both packets before the timer pops, but parse them afterwards.
	if _, err := e.input.r.Peek(len(packet)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(850 * time.Millisecond)
	for _, want := range []key{keyKeyboardReport, 3} {
		got, _, err := e.input.nextForPrompt(true)
		if err != nil || got != want {
			t.Fatalf("got %v, %v; want %v", got, err, want)
		}
	}
}
