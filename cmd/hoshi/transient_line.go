package main

import (
	"fmt"
	"io"
	"sync"

	"github.com/charmbracelet/x/ansi"
)

// transientLine owns one rewritten terminal line and erases it on Clear.
type transientLine struct {
	mu      sync.Mutex
	out     io.Writer
	width   int
	visible bool
}

func (a *app) newTransientLine() *transientLine {
	width := 0
	if a.replySize != nil {
		width, _ = a.replySize()
	}
	return &transientLine{out: a.out, width: width}
}

func (t *transientLine) Set(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.out == nil {
		return
	}
	if t.width > 1 {
		text = ansi.Truncate(text, t.width-1, "…")
	}
	fmt.Fprint(t.out, "\r\x1b[2K", text)
	t.visible = true
}

func (t *transientLine) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.out == nil || !t.visible {
		return
	}
	fmt.Fprint(t.out, "\r\x1b[2K")
	t.visible = false
}
