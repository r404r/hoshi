//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"golang.org/x/sys/unix"
)

func TestSessionPTYComposerAboveStatus(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	root := t.TempDir()
	home, work := filepath.Join(root, "home"), filepath.Join(root, "work")
	for _, dir := range []string{home, work} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(root, "hoshi")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	piPath := filepath.Join(work, "pi.jsonl")
	source := fmt.Sprintf("{\"type\":\"session\",\"version\":3,\"id\":\"external\",\"cwd\":%q,\"timestamp\":\"2026-01-01T00:00:00.000Z\"}\n"+
		"{\"type\":\"message\",\"id\":\"u\",\"parentId\":null,\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"message\":{\"role\":\"user\",\"content\":\"Pi layout fixture\"}}\n", work)
	if err := os.WriteFile(piPath, []byte(source), 0400); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, composer, status string
	}{
		{"pi-read-only", piPath, "›", "no-model"},
		{"hoshi", filepath.Join(work, "hoshi.jsonl"), "›", "layout-fixture"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket := filepath.Join(root, tc.name+".sock")
			run := func(args ...string) ([]byte, error) {
				cmd := exec.Command(tmux, append([]string{"-S", socket}, args...)...)
				cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TERM=xterm-256color",
					"PI_CODING_AGENT_DIR=" + filepath.Join(home, "pi"), "GIT_CONFIG_NOSYSTEM=1"}
				return cmd.CombinedOutput()
			}
			mustRun := func(args ...string) string {
				t.Helper()
				out, err := run(args...)
				if err != nil {
					t.Fatalf("tmux %v: %v\n%s", args, err, out)
				}
				return string(out)
			}
			t.Cleanup(func() { _, _ = run("kill-server") })
			mustRun("-f", "/dev/null", "new-session", "-d", "-x", "100", "-y", "24", "-c", work,
				binary, "--no-tabs", "--session", tc.path, "--lang", "en", "--provider", "openai",
				"--endpoint", "http://127.0.0.1:1/v1/chat/completions", "--model", "layout-fixture")
			check := func(width, height int, composer, search string) {
				t.Helper()
				var screen string
				for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
					screen = mustRun("capture-pane", "-p")
					rows := strings.Split(strings.TrimSuffix(screen, "\n"), "\n")
					if len(rows) == height && strings.Contains(rows[height-1], tc.status) &&
						strings.Contains(rows[height-2], composer) &&
						strings.Contains(rows[height-3], search) {
						return
					}
				}
				t.Errorf("at %dx%d, expected composer %q directly above the status bar (search %q):\n%s", width, height, composer, search, screen)
			}
			check(100, 24, tc.composer, "")
			for _, size := range [][2]int{{48, 14}, {144, 26}, {144, 38}} {
				mustRun("resize-window", "-x", strconv.Itoa(size[0]), "-y", strconv.Itoa(size[1]))
				check(size[0], size[1], tc.composer, "")
			}
			if tc.path == piPath {
				mustRun("send-keys", "-l", "/fixture")
				check(144, 38, tc.composer, "/fixture  1/1")
				mustRun("send-keys", "Enter", "Enter")
				check(144, 38, tc.composer, "")
			} else {
				mustRun("send-keys", "i")
				mustRun("send-keys", "-l", "editable draft")
				check(144, 38, "editable draft", "")
			}
		})
	}
	if got, err := os.ReadFile(piPath); err != nil || string(got) != source {
		t.Fatalf("Pi fixture changed: %v", err)
	}
}

func TestExternalPiPTYMenuCleanAndBlockedModel(t *testing.T) {
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skip(err)
	}
	defer unix.Close(master)
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer slave.Close()
	if err := unix.IoctlSetWinsize(master, unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 100}); err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(master, true); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	path := filepath.Join(root, "pi.jsonl")
	source := []byte("{\"type\":\"session\",\"version\":3,\"id\":\"external\"}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"hello\"}}\n")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	session, err := store.OpenPiPath(path)
	if err != nil {
		t.Fatal(err)
	}
	editor := terminal.New(slave, slave)
	policy := terminal.DefaultBrowserPolicy()
	editor.BrowserPolicy = &policy
	editor.Suggest = func(string) []terminal.Completion {
		return []terminal.Completion{{Value: "/clean", Label: "/clean Clean"}, {Value: "/model", Label: "/model Model"}}
	}
	window := terminal.NewChatWindow(slave, func() (int, int, int) { return 100, 1, 20 })
	a := &app{editor: editor, session: session, prefs: store.Store{Root: filepath.Join(root, "prefs"), Enabled: true}, chatWindow: window, out: slave, printErrors: slave, lang: "en"}
	wait := func(s string) {
		t.Helper()
		var out strings.Builder
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			buf := make([]byte, 8192)
			if n, _ := unix.Read(master, buf); n > 0 {
				out.Write(buf[:n])
				if strings.Contains(out.String(), s) {
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("missing %q in terminal output: %q", s, out.String())
	}
	done := make(chan bool, 1)
	go func() { done <- a.browseExternalPi() }()
	wait("Read-only · fork to edit")
	if _, err := unix.Write(master, []byte(" vf")); err != nil {
		t.Fatal(err)
	}
	select {
	case keep := <-done:
		if !keep {
			t.Fatal("clean command exited")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("clean menu stalled")
	}
	if !window.FocusedTools() {
		t.Fatal("clean mode was not enabled")
	}
	go func() { done <- a.browseExternalPi() }()
	wait("Read-only · fork to edit")
	if _, err := unix.Write(master, []byte("  ")); err != nil {
		t.Fatal(err)
	}
	wait("Switch model")
	if _, err := unix.Write(master, []byte("\x1b")); err != nil {
		t.Fatal(err)
	}
	select {
	case keep := <-done:
		if !keep {
			t.Fatal("model menu exited")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("model menu stalled")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(source) {
		t.Fatalf("Pi source changed: %v", err)
	}
}
