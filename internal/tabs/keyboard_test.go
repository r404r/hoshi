package tabs

import (
	"bytes"
	"io"
	"testing"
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
	h, c := testHost()
	p := &recordingPTY{}
	c.views[0].Session = &Session{PTY: p, EncodeEscape: true}
	h.keyboard = kkp.New(io.Discard)
	h.keyboard.Start()
	defer h.keyboard.Stop()
	const paste = "\x1b[200~\x1b[?0u\x1b[201~"
	feed(h, paste[:2])
	h.consume(true)
	feed(h, paste[2:])
	if got := p.input.String(); got != paste {
		t.Fatalf("child=%q", got)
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
