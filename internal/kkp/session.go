// Package kkp negotiates disambiguated keys with Windows Terminal. Only the
// owner of the physical screen participates; no extra stdin reader is started.
package kkp

import (
	"io"
	"sync"
	"time"
)

const (
	query = "\x1b[?u"
	push  = "\x1b[>1u"
	pop   = "\x1b[<1u"
)

// Session consumes complete CSI packets from the existing input parser. The
// deadline can restore the keyboard even while ReadConsole is blocked. The
// writer must support concurrent writes (the console file, not a UI buffer).
type Session struct {
	mu                              sync.Mutex
	out                             io.Writer
	timer                           *time.Timer
	pushed, disabled, everConfirmed bool
}

func New(out io.Writer) *Session { return &Session{out: out} }

func (s *Session) Start() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disabled || s.timer != nil || s.pushed {
		return
	}
	s.ask(query)
}

func (s *Session) ask(packet string) {
	if n, err := io.WriteString(s.out, packet); err != nil || n != len(packet) {
		s.stop()
		s.disabled = true
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(750*time.Millisecond, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.timer == timer {
			s.stop()
		}
	})
	s.timer = timer
}

// Stop is synchronous with any timeout pop. Call before changing screens,
// restoring cooked mode or acknowledging a handoff to a different reader.
func (s *Session) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop()
}

func (s *Session) stop() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
		// Responses have no transaction ID. Don't start a fresh negotiation while
		// an old reply could still be in flight.
		s.disabled = true
	}
	if s.pushed {
		s.pushed = false
		if n, err := io.WriteString(s.out, pop); err != nil || n != len(pop) {
			s.disabled = true
		}
	}
}

// Translate returns an empty string for protocol replies, including late
// replies. Never call it on the contents of a bracketed paste.
func (s *Session) Translate(seq string) string {
	if s == nil {
		return seq
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if report(seq) {
		if s.timer != nil {
			switch {
			case !s.pushed && seq == "\x1b[?0u":
				s.timer.Stop()
				s.pushed = true
				s.ask(push + query)
			case s.pushed && seq == "\x1b[?1u":
				s.timer.Stop()
				s.timer = nil
				s.everConfirmed = true
			default:
				s.stop()
			}
		}
		return ""
	}
	// A key may precede the confirmation or be buffered across Stop.
	if s.pushed || s.everConfirmed {
		return legacy(seq)
	}
	return seq
}
