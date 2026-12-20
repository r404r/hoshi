//go:build !windows

package tabs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSessionBridgesInputAndParsesCSIOutput(t *testing.T) {
	s, err := Start(context.Background(), "/bin/sh", []string{"-c", `printf '\033[31mready\033[0m\r\n'; IFS= read -r line; printf '\033[2Jinput:%s\r\n' "$line"; IFS= read -r ack`}, "", nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	waitFor := func(description string, predicate func(string) bool) string {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			got := s.Render()
			if predicate(got) {
				return got
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s, screen was %q", description, s.Render())
		return ""
	}

	waitFor("CSI output", func(screen string) bool {
		return strings.Contains(screen, "ready")
	})
	if cell := s.Screen.CellAt(0, 0); cell == nil || cell.Content != "r" || cell.Style.Fg == nil {
		t.Fatalf("CSI style was not applied: %#v", cell)
	}

	s.SendText("hello\n")
	waitFor("echoed input", func(screen string) bool {
		return strings.Contains(screen, "input:hello")
	})

	s.SendText("ack\n")
	if err := <-s.Done; err != nil {
		t.Fatalf("shell exited with error: %v", err)
	}
}

func TestSessionCloseIsIdempotentAndUnblocksLoops(t *testing.T) {
	s, err := Start(context.Background(), "/bin/sh", []string{"-c", `while read -r line; do :; done`}, "", nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}

	closed := make(chan struct{})
	go func() {
		_ = s.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not unblock PTY loops")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := s.WriteInput([]byte("after-close")); !errors.Is(err, ErrExited) {
		t.Fatalf("WriteInput after close = %v, want ErrExited", err)
	}
}

func TestSessionForwardsSafeOSC52FromChild(t *testing.T) {
	s, err := Start(context.Background(), "/bin/sh", []string{"-c", `printf '\033]52;c;SGVsbG8=\a'; sleep 1`}, "", nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.takeClipboard(); string(got) == "\x1b]52;c;SGVsbG8=\x07" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("OSC 52 was not captured")
}

func TestSessionKeepsTrailingOutputAfterChildExit(t *testing.T) {
	for attempt := 0; attempt < 20; attempt++ {
		s, err := Start(context.Background(), "/bin/sh", []string{"-c", `i=0; while [ "$i" -lt 1000 ]; do printf 'output\r\n'; i=$((i+1)); done; printf trailing`}, "", nil, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if err := <-s.Done; err != nil {
			t.Fatalf("child exit: %v", err)
		}
		if !strings.Contains(s.Render(), "trailing") {
			t.Fatalf("attempt %d: trailing output lost: %q", attempt, s.Render())
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionResizeReachesChildAndInvalidatesHostRender(t *testing.T) {
	s, err := Start(context.Background(), "/bin/sh", []string{"-c", `stty size; IFS= read -r line; stty size; IFS= read -r line`}, "", nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(s.render(), want) {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("child did not report %q: %q", want, s.Render())
	}
	waitFor("24 80")
	if err := s.Resize(60, 12); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteInput([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	waitFor("12 60")
	if s.Screen.Width() != 60 || s.Screen.Height() != 12 {
		t.Fatal("emulator size did not follow PTY size")
	}
}

func TestSessionTerminationKillsSameGroupDescendants(t *testing.T) {
	for _, mode := range []string{"close", "context"} {
		t.Run(mode, func(t *testing.T) {
			// This process deliberately shares the test runner's process group.
			// A tab shutdown must leave it alive.
			unrelated := exec.Command("sleep", "60")
			if err := unrelated.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = unrelated.Process.Kill(); _ = unrelated.Wait() })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			pidFile := filepath.Join(t.TempDir(), "descendant.pid")
			s, err := Start(ctx, "/bin/sh", []string{"-c", `trap '' HUP TERM; sleep 60 & printf '%s' "$!" > "$1"; wait`, "sh", pidFile}, "", nil, 80, 24)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			var pid int
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				data, _ := os.ReadFile(pidFile)
				pid, _ = strconv.Atoi(string(data))
				if pid > 1 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if pid <= 1 {
				t.Fatal("descendant did not report its PID")
			}
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			if mode == "close" {
				go s.Close()
			} else {
				cancel()
			}
			select {
			case <-s.Done:
			case <-time.After(3 * time.Second):
				t.Fatal("termination did not complete")
			}
			deadline = time.Now().Add(time.Second)
			for time.Now().Before(deadline) && tabTestProcessRunning(pid) {
				time.Sleep(10 * time.Millisecond)
			}
			if tabTestProcessRunning(pid) {
				t.Errorf("same-group descendant %d survived %s", pid, mode)
			}
			if err := unrelated.Process.Signal(syscall.Signal(0)); err != nil {
				t.Errorf("unrelated process was affected: %v", err)
			}
		})
	}
}

func tabTestProcessRunning(pid int) bool {
	// Orphaned children can remain zombies until the system reaper runs.
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	state := strings.TrimSpace(string(out))
	return err == nil && state != "" && !strings.HasPrefix(state, "Z")
}

func TestSessionCloseWithDescendantHoldingPTY(t *testing.T) {
	s, err := Start(context.Background(), "/bin/sh", []string{"-c", `printf ready; sleep 1 & wait`}, "", nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(s.Render(), "ready") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Close blocked on descendant's slave descriptor for %s", elapsed)
	}
}

func TestSessionClosePreservesDoneErrorAndResizeReturnsErrExited(t *testing.T) {
	s, err := Start(context.Background(), "/bin/sh", []string{"-c", `exit 7`}, "", nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.ExitError() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := <-s.Done; err == nil {
		t.Fatal("Close() consumed non-zero exit error from s.Done")
	}
	if err := s.Resize(90, 30); !errors.Is(err, ErrExited) {
		t.Fatalf("Resize after close = %v, want ErrExited", err)
	}
}

func TestTabProcessReceivesOnlyExplicitControlSettings(t *testing.T) {
	t.Setenv("HOSHI_TAB_TOKEN", "stale")
	t.Setenv("HOSHI_TAB_ID", "stale")
	s, err := Start(t.Context(), "/bin/sh", []string{"-c", `test "$HOSHI_TAB_ID" = current && test -z "${HOSHI_TAB_TOKEN+x}" && test "$TERM" = xterm-256color`}, "", []string{"HOSHI_TAB_ID=current"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := <-s.Done; err != nil {
		t.Fatal(err)
	}
}
