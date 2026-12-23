package terminal

import (
	"fmt"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func tabInput(t *testing.T) (*input, func(string)) {
	t.Helper()
	t.Setenv("HOSHI_TAB_CHILD", "1")
	t.Setenv("HOSHI_TAB_ID", "test")
	t.Setenv("HOSHI_TAB_ENDPOINT", "fixture")
	t.Setenv("HOSHI_TAB_TOKEN", "fixture")
	master, slave := openScrollPTY(t)
	fd := int(slave.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Restore(fd, state) })
	in := &New(slave, slave).input
	in.fd = fd
	return in, func(s string) {
		if _, err := unix.Write(master, []byte(s)); err != nil {
			t.Error(err)
		}
	}
}

func TestTabPasteSplit(t *testing.T) {
	const opener = "\x1b[200~"
	for cut := 1; cut < len(opener); cut++ {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			in, write := tabInput(t)
			write(opener[:cut])
			done := make(chan struct{})
			go func() {
				defer close(done)
				time.Sleep(180 * time.Millisecond)
				write(opener[cut:] + "A\r\nB\x1b[201~\r")
			}()
			k, text, err := in.nextRaw()
			<-done
			if err != nil || k != keyPaste || text != "A\nB" {
				t.Fatalf("paste: %v %q %v", k, text, err)
			}
			if k, _, err = in.nextRaw(); err != nil || k != '\r' {
				t.Fatalf("enter: %v %v", k, err)
			}
		})
	}
}

func TestTabPasteDeadline(t *testing.T) {
	for _, tc := range []struct {
		name, seq, tail string
		min, max        time.Duration
	}{
		{"encoded", "\x1b[27ux", "x", 0, 150},
		{"partial", "\x1b[20", "[20", 250, 650},
		{"bare", "\x1b", "", 250, 650},
		{"ordinary", "\x1b", "", 40, 180},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, write := tabInput(t)
			if tc.name == "ordinary" {
				t.Setenv("HOSHI_TAB_CHILD", "")
			}
			write(tc.seq)
			start := time.Now()
			k, _, err := in.nextRaw()
			elapsed := time.Since(start)
			if err != nil || k != 27 || elapsed < tc.min*time.Millisecond || elapsed > tc.max*time.Millisecond {
				t.Fatalf("Esc %v %v after %v", k, err, elapsed)
			}
			for _, r := range tc.tail {
				if !in.ready(50) {
					t.Fatal("missing suffix")
				}
				if k, s, err := in.nextRaw(); k != keyText || s != string(r) || err != nil {
					t.Fatalf("suffix %v %q %v", k, s, err)
				}
			}
		})
	}
}

func TestTabPasteLateLetter(t *testing.T) {
	in, write := tabInput(t)
	write("\x1b")
	done := make(chan struct{})
	go func() { defer close(done); time.Sleep(100 * time.Millisecond); write("a") }()
	k, _, err := in.nextRaw()
	<-done
	if err != nil || k != 27 || !in.ready(50) {
		t.Fatalf("expected Esc then a, got %v %v", k, err)
	}
	if k, s, err := in.nextRaw(); k != keyText || s != "a" || err != nil {
		t.Fatalf("suffix %v %q %v", k, s, err)
	}
}

func TestTabPasteLateMismatch(t *testing.T) {
	in, write := tabInput(t)
	write("\x1b[20")
	done := make(chan struct{})
	go func() { defer close(done); time.Sleep(190 * time.Millisecond); write("X\r") }()
	k, _, err := in.nextRaw()
	<-done
	if err != nil || k != 27 {
		t.Fatalf("expected Esc, got %v %v", k, err)
	}
	for _, want := range "[20X\r" {
		if !in.ready(50) {
			t.Fatal("missing suffix")
		}
		k, s, err := in.nextRaw()
		if err != nil || (k == keyText && s != string(want)) || (k != keyText && k != key(want)) {
			t.Fatalf("want %q got %v %q %v", want, k, s, err)
		}
	}
}
