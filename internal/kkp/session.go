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
	replyUntil, drainUntil          time.Time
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
	// Allow one additional query interval for a reply in flight after rollback.
	s.replyUntil = time.Now().Add(1500 * time.Millisecond)
	var timer *time.Timer
	timer = time.AfterFunc(750*time.Millisecond, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.timer == timer {
			// Only a pushed mode can have encoded keys in flight. Keep the
			// original deadline even if a late reply closes the probe window.
			if s.pushed {
				s.drainUntil = s.replyUntil
			}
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
	s.replyUntil = time.Time{}
	s.drainUntil = time.Time{}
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

// Active reports whether the current push was confirmed and not popped.
// Unlike Translate, it never counts buffered keys from an earlier mode.
func (s *Session) Active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pushed && s.timer == nil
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
		s.replyUntil = time.Time{}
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
	if s.pushed || s.everConfirmed || time.Now().Before(s.drainUntil) {
		return legacy(seq)
	}
	return seq
}

// Probe returns the length of a complete report at the head of b, or a
// bounded inter-byte wait for a possible reply. Neither consumes any input.
// Stop and receipt of the reply close the window; timeout rollback does not.
func (s *Session) Probe(b []byte) (int, time.Duration) {
	if s == nil || len(b) == 0 || b[0] != 0x1b {
		return 0, 0
	}
	const start = "\x1b[?"
	for i := 1; i < len(b); i++ {
		if i < len(start) {
			if b[i] != start[i] {
				return 0, 0
			}
			continue
		}
		if b[i] == 'u' && report(string(b[:i+1])) {
			return i + 1, 0
		}
		if i >= 8 || b[i] < '0' || b[i] > '9' {
			return 0, 0
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := 320 * time.Millisecond
	if len(b) == 1 {
		limit = 180 * time.Millisecond
	}
	return 0, max(0, min(limit, time.Until(s.replyUntil)))
}
