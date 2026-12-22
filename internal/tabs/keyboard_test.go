package tabs

import (
	"bytes"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iamcheyan/hoshi/internal/kkp"
)

func TestKeyboardFragments(t *testing.T) {
	h, c := testHost()
	var out bytes.Buffer
	h.keyboard = kkp.New(&out)
	h.keyboard.Start()
	defer h.keyboard.Stop()
	feed := func(s string) {
		for _, b := range []byte(s) {
			h.pending = append(h.pending, b)
			h.consume(false)
		}
	}
	feed("\x1b[200~\x1b[?0u\x1b[201~")
	if out.String() != "\x1b[?u" {
		t.Fatal("paste initiated negotiation")
	}
	feed("\x1b[")
	h.consume(true)
	feed("?0u\x1b[?1u\x1b[110;195u")
	if len(c.actions) != 1 || c.actions[0][0] != "new" {
		t.Fatal(c.actions)
	}
	h.list = true
	feed("\x1b[27u")
	if h.list {
		t.Fatal("Esc lost")
	}
	h.closeID = "one"
	feed("\x1b[99;197u")
	if h.closeID != "" {
		t.Fatal("Ctrl+C lost")
	}
	h.keyboard.Stop()
	if out.String() != "\x1b[?u\x1b[>1u\x1b[?u\x1b[<1u" {
		t.Fatal(out.String())
	}
}

func TestKeyboardEscSplit(t *testing.T) {
	h, c := testHost()
	p := &recordingPTY{}
	c.views[0].Session = &Session{PTY: p, EncodeEscape: true}
	h.keyboard = kkp.New(io.Discard)
	h.keyboard.Start()
	defer h.keyboard.Stop()
	feed(h, "iA\x1b")
	time.Sleep(40 * time.Millisecond)
	h.consume(true)
	feed(h, "[?0uB\r")
	if got := p.input.String(); got != "iAB\r" {
		t.Fatalf("child=%q", got)
	}
}

func TestKeyboardDeferredInput(t *testing.T) {
	for _, suffix := range []string{"", "n", "[?1X", "[?1", "\x1b[200~\x1b[?0u\x1b[201~"} {
		t.Run(suffix, func(t *testing.T) {
			h, c := testHost()
			p := &recordingPTY{}
			c.views[0].Session = &Session{PTY: p, EncodeEscape: true}
			h.keyboard = kkp.New(io.Discard)
			h.keyboard.Start()
			defer h.keyboard.Stop()
			feed(h, "\x1b")
			h.consume(true)
			if p.input.Len() != 0 {
				t.Fatal("premature Esc")
			}
			feed(h, suffix)
			if len(h.pending) > 0 {
				time.Sleep(360 * time.Millisecond)
				h.consume(true)
			}
			if got := p.input.String(); got != "\x1b[27u"+suffix {
				t.Fatalf("child=%q", got)
			}
		})
	}
}

func TestKeyboardSplitPaste(t *testing.T) {
	const paste = bracketedPasteStart + "A\x1b[?0uB" + bracketedPasteEnd
	for _, marker := range []string{bracketedPasteStart, bracketedPasteEnd} {
		for i := 1; i < len(marker); i++ {
			t.Run(fmt.Sprintf("%s/%d", marker[2:], i), func(t *testing.T) {
				h, c := testHost()
				p := &recordingPTY{}
				c.views[0].Session = &Session{PTY: p, EncodeEscape: true}
				var out bytes.Buffer
				h.keyboard = kkp.New(&out)
				h.keyboard.Start()
				defer h.keyboard.Stop()
				cut := i
				if marker == bracketedPasteEnd {
					cut += len(paste) - len(marker)
				}
				feed(h, paste[:cut])
				time.Sleep(40 * time.Millisecond)
				h.consume(true)
				time.Sleep(60 * time.Millisecond)
				rest := paste[cut:]
				want := "\x1b[?u"
				if marker == bracketedPasteEnd {
					rest += "\x1b[?0u\x1b[?1u"
					want += "\x1b[>1u\x1b[?u\x1b[<1u"
				}
				feed(h, rest)
				h.keyboard.Stop()
				if p.input.String() != paste || out.String() != want || h.paste || len(h.pending) != 0 {
					t.Fatalf("child=%q protocol=%q paste=%v pending=%q", p.input.String(), out.String(), h.paste, h.pending)
				}
			})
		}
	}
}

func TestKeyboardPastePrefix(t *testing.T) {
	for _, suffix := range []string{"X\r", ""} {
		t.Run("suffix="+suffix, func(t *testing.T) {
			h, c := testHost()
			p := &recordingPTY{}
			c.views[0].Session = &Session{PTY: p, EncodeEscape: true}
			h.keyboard = kkp.New(io.Discard)
			h.keyboard.Start()
			defer h.keyboard.Stop()
			const prefix = "\x1b[200"
			feed(h, prefix)
			h.consume(true)
			if p.input.Len() != 0 {
				t.Fatal("premature flush")
			}
			if suffix == "" {
				time.Sleep(360 * time.Millisecond)
				h.consume(true)
			} else {
				feed(h, suffix)
			}
			if got := p.input.String(); got != prefix+suffix || len(h.pending) != 0 {
				t.Fatalf("child=%q pending=%q", got, h.pending)
			}
		})
	}
}

func TestKeyboardMismatch(t *testing.T) {
	h, c := testHost()
	p := &recordingPTY{}
	c.views[0].Session = &Session{PTY: p, EncodeEscape: true}
	h.keyboard = kkp.New(io.Discard)
	h.keyboard.Start()
	defer h.keyboard.Stop()
	feed(h, "\x1b[?1\r")
	if got := p.input.String(); got != "\x1b[27u[?1\r" {
		t.Fatalf("child=%q pending=%q", got, h.pending)
	}
}

func TestConfirmedPaste(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, c := testHost()
		p := &recordingPTY{}
		c.views[0].Session = &Session{PTY: p, EncodeEscape: true}
		h.keyboard = kkp.New(io.Discard)
		h.keyboard.Start()
		defer h.keyboard.Stop()
		feed(h, "\x1b[?0u\x1b[?1u")
		split := func(s string, cut int, want string) {
			t.Helper()
			p.input.Reset()
			feed(h, s[:cut])
			time.Sleep(40 * time.Millisecond)
			h.consume(true)
			if p.input.Len() != 0 || time.Until(h.reportDeadline) <= 60*time.Millisecond {
				t.Fatalf("premature flush at %d: %q", cut, p.input.String())
			}
			time.Sleep(60 * time.Millisecond)
			feed(h, s[cut:])
			if got := p.input.String(); got != want {
				t.Errorf("cut %d: %q want %q", cut, got, want)
			}
		}
		for cut := 1; cut < len(bracketedPasteStart); cut++ {
			for _, sep := range []string{"\r", "\r\n", "\n"} {
				s := bracketedPasteStart + "A" + sep + "B" + bracketedPasteEnd
				split(s, cut, s)
			}
		}
		split("\x1b[99;5u\x1b[27u", 1, "\x03\x1b[27u")
		p.input.Reset()
		feed(h, "\x1b")
		time.Sleep(320 * time.Millisecond)
		h.consume(true)
		if got := p.input.String(); got != "\x1b[27u" {
			t.Errorf("expired Esc: %q", got)
		}
		h.keyboard.Stop()
		p.input.Reset()
		feed(h, "\x1b")
		h.consume(true)
		if p.input.String() != "\x1b[27u" {
			t.Error("delayed after Stop")
		}
	})
}
