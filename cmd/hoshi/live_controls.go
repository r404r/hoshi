package main

import (
	"bytes"
	"strings"
	"sync"

	"github.com/iamcheyan/hoshi/internal/terminal"
)

// liveControls owns the next-turn preferences. Only the busy input loop calls
// callbacks; no picker is allowed to read stdin or wait for keys under uiMu.
type liveControls struct {
	active  *app
	next    *app
	mu      *sync.Mutex
	pending <-chan terminal.BusyMenuResult
	changed bool
}

func (c *liveControls) show(m terminal.BusyMenuResult) {
	ch := make(chan terminal.BusyMenuResult, 1)
	ch <- m
	c.pending = ch
}
func (c *liveControls) notice(title, text string) {
	c.show(terminal.BusyMenuResult{Title: title, Choices: []terminal.Choice{{Label: clean(text)}}})
}

func (c *liveControls) finish() {
	if !c.changed {
		return
	}
	a, n := c.active, c.next
	a.cfg.RelativeNumber = n.cfg.RelativeNumber
	a.cfg.ShowScrollbar = n.cfg.ShowScrollbar
	a.cfg.Thinking, a.cfg.Style, a.cfg.Harness, a.lang = n.cfg.Thinking, n.cfg.Style, n.cfg.Harness, n.lang
}
func (c *liveControls) handle(msg string, words []string, back func()) bool {
	a := c.active
	if c.next == nil {
		c.next = &app{cfg: a.cfg, session: a.session, lang: a.lang, prefs: a.prefs, history: a.history, backend: a.backend}
	}
	n := c.next
	n.cfg.Theme = a.cfg.Theme
	cmd := strings.ToLower(words[0])
	if cmd == "/thinking" {
		cmd = "/think"
	}
	if cmd == "/settings" && len(words) == 1 {
		items := n.settingsChoices()
		m := terminal.BusyMenuResult{Title: n.tr("设置", "Settings", "設定"), Choices: items}
		m.Select = func(i int) {
			if i < 0 || i >= len(items) {
				return
			}
			sub := items[i].Search
			parent := func() { a.editor.BusyCommand("/settings") }
			c.mu.Lock()
			handled := c.handle(sub, []string{sub}, parent)
			c.mu.Unlock()
			if !handled {
				a.editor.BusyCommand(sub)
			}
		}
		c.show(m)
		return true
	}
	if len(words) == 1 {
		title, labels, values, initial := n.settingOptions(cmd)
		if len(values) > 0 {
			m := terminal.BusyMenuResult{Title: title, Initial: initial, Back: back}
			for i, l := range labels {
				m.Choices = append(m.Choices, terminal.Choice{Label: l, Current: i == initial})
			}
			m.Select = func(i int) {
				if i < 0 || i >= len(values) {
					return
				}
				a.editor.BusyCommand(cmd + " " + values[i])
				if back != nil && c.pending == nil {
					back()
				}
			}
			c.show(m)
			return true
		}
	}
	view := a
	if cmd == "/config" {
		view = n
	}
	if title, items := view.infoPopup(msg); len(items) > 0 {
		c.show(terminal.BusyMenuResult{Title: title, Choices: items, Back: back, Select: func(int) {
			if back != nil {
				back()
			}
		}})
		return true
	}
	if len(words) > 1 {
		switch cmd {
		case "/set", "/scrollbar", "/think", "/style", "/harness", "/lang", "/tabbar", "/config-source":
			var out, errs bytes.Buffer
			n.out = &out
			n.printErrors = &errs
			n.command(msg)
			if cmd == "/set" && a.editor != nil {
				a.editor.RelativeLineNumbers = n.cfg.RelativeNumber
			}
			if cmd == "/scrollbar" {
				if a.editor != nil {
					a.editor.HideScrollbar = !n.cfg.ShowScrollbar
				}
				if a.chatWindow != nil {
					a.chatWindow.SetScrollbarVisible(n.cfg.ShowScrollbar)
				}
			}
			c.changed = true
			if errs.Len() > 0 || strings.Contains(out.String(), "Usage:") || strings.Contains(out.String(), "用法") || strings.Contains(out.String(), "使い方") {
				c.show(terminal.BusyMenuResult{Title: cmd, Choices: []terminal.Choice{{Label: strings.TrimSpace(errs.String() + out.String())}}})
			}
			return true
		}
	}
	return false
}
