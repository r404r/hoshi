package kkp

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestHandshake(t *testing.T) {
	for _, tc := range []struct{ name, initial, active, want string }{
		{"already set", "?3u", "", query},
		{"not enabled", "?0u", "?0u", query + push + query + pop},
		{"unexpected", "?0u", "?2u", query + push + query + pop},
		{"success", "?0u", "?1u", query + push + query + pop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			s := New(&out)
			s.Start()
			defer s.Stop()
			if got := s.Translate("\x1b[99;5u"); got != "\x1b[99;5u" {
				t.Fatal(got)
			}
			for _, r := range []string{tc.initial, tc.active} {
				if r != "" && s.Translate("\x1b["+r) != "" {
					t.Fatal("leaked reply")
				}
			}
			if tc.name == "success" {
				if s.Translate("\x1b[99;5u") != "\x03" {
					t.Fatal("Ctrl+C lost")
				}
				if strings.Contains(out.String(), pop) {
					t.Fatal("premature pop")
				}
			}
			s.Stop()
			s.Stop()
			if got := out.String(); got != tc.want {
				t.Fatalf("%q", got)
			}
		})
	}
}

func TestKeyboardTimeout(t *testing.T) {
	var out bytes.Buffer
	s := New(&out)
	s.Start()
	defer s.Stop()
	s.Translate("\x1b[?0u")
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		done := s.disabled
		s.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no rollback while input idle")
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.Start()
	for _, r := range []string{"\x1b[?1u", "\x1b[?0u"} {
		if s.Translate(r) != "" {
			t.Fatal("leaked late reply")
		}
	}
	s.Stop()
	if out.String() != query+push+query+pop {
		t.Fatalf("%q", out.String())
	}
}

type faulty struct{ packets []string }

func (f *faulty) Write(p []byte) (int, error) {
	f.packets = append(f.packets, string(p))
	if len(f.packets) == 2 {
		return len(push), errors.New("short write")
	}
	return len(p), nil
}
func TestKeyboardPartialWrite(t *testing.T) {
	out := new(faulty)
	s := New(out)
	s.Start()
	s.Translate("\x1b[?0u")
	s.Stop()
	if len(out.packets) != 3 || out.packets[2] != pop {
		t.Fatal(out.packets)
	}
}

func TestKeyboardReplyWindow(t *testing.T) {
	for _, mode := range []string{"success", "expired", "pause", "late"} {
		t.Run(mode, func(t *testing.T) {
			var out bytes.Buffer
			s := New(&out)
			s.Start()
			defer s.Stop()
			check := func(want bool) {
				t.Helper()
				for _, prefix := range []string{"\x1b", "\x1b[", "\x1b[?1"} {
					if _, wait := s.Probe([]byte(prefix)); (wait > 0) != want {
						t.Fatalf("prefix %q wait %v", prefix, wait)
					}
				}
			}
			check(true)
			s.Translate("\x1b[?0u")
			check(true)
			switch mode {
			case "success":
				s.Translate("\x1b[?1u")
			case "pause":
				s.Stop()
				s.Start()
			case "late", "expired":
				s.mu.Lock()
				s.stop()
				if mode == "expired" {
					s.replyUntil = time.Now().Add(-time.Second)
				}
				s.mu.Unlock()
				if mode == "late" {
					check(true)
					s.Translate("\x1b[?1u")
				}
			}
			check(false)
			s.Stop()
			if out.String() != query+push+query+pop {
				t.Fatalf("writes=%q", out.String())
			}
		})
	}
}

func TestRollbackKeys(t *testing.T) {
	const cancel = "\x1b[99;5u"
	for _, mode := range []string{"timeout", "stop", "no push", "expired"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var out bytes.Buffer
				s := New(&out)
				s.Start()
				defer s.Stop()
				want := query
				if mode != "no push" {
					s.Translate("\x1b[?0u")
					want += push + query + pop
				}
				time.Sleep(850 * time.Millisecond)
				if mode == "stop" {
					s.Stop()
				}
				if mode == "expired" {
					time.Sleep(750 * time.Millisecond)
				}
				s.Translate("\x1b[?1u")
				s.Start()
				if s.Active() {
					t.Fatal("late reply reactivated keyboard")
				}
				key := cancel
				if mode == "timeout" {
					key = "\x03"
				}
				if got := s.Translate(cancel); got != key {
					t.Errorf("got %q want %q", got, key)
				}
				s.Stop()
				if out.String() != want {
					t.Fatalf("unexpected negotiation %q", out.String())
				}
			})
		})
	}
}
