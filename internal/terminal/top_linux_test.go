//go:build linux

package terminal

import (
	"bytes"
	"strings"
	"testing"

	"github.com/creack/pty"
)

func TestPaintTopSynchronizesOnlyChangedOverlayFrames(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	if err := pty.Setsize(slave, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	message := "Reading 10%"
	e := &Editor{in: slave, display: slave, out: &out, top: func(int) []string { return []string{message} }}
	e.PaintTop()
	first := out.String()
	if !strings.HasPrefix(first, "\x1b[?2026h") || !strings.HasSuffix(first, "\x1b[?2026l") {
		t.Fatalf("top overlay was not synchronized: %q", first)
	}
	out.Reset()
	e.PaintTop()
	if out.Len() != 0 {
		t.Fatalf("unchanged top overlay repainted: %q", out.String())
	}
	message = "Reading 11%"
	e.PaintTop()
	if !strings.Contains(out.String(), "\x1b[?2026h") || !strings.Contains(out.String(), "Reading 11%") {
		t.Fatalf("changed top overlay did not use a synchronized frame: %q", out.String())
	}
}
