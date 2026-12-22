package tabs

import (
	"bytes"
	"testing"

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
