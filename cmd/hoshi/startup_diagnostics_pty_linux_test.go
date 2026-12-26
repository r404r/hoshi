//go:build linux

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const startupLogHint = "Hoshi startup logs:"

func startDiagnosticPTY(p *draftTabPTY, extra ...string) {
	p.t.Helper()
	args := []string{"-f", "/dev/null", "new-session", "-d", "-x", "160", "-y", "36", "-c", p.work,
		"sh", "-c", `"$@"; rc=$?; printf '\nPTY-EXIT=%s\n' "$rc"; sleep 30`, "hoshi-test",
		p.binary, "--debug-startup", "--session-dir", p.sessions, "--harness", "chat"}
	p.mustRun(append(args, extra...)...)
}

func diagnosticBase(p *draftTabPTY) string {
	return filepath.Join(p.dir, "home", "state", "hoshi", "diagnostics")
}

func diagnosticRun(p *draftTabPTY, exit string, markers ...string) string {
	p.t.Helper()
	p.waitText("PTY-EXIT=" + exit)
	// Join only soft wraps; a hard break inside the printed path must still fail.
	screen := p.mustRun("capture-pane", "-p", "-J")
	dirs, err := filepath.Glob(filepath.Join(diagnosticBase(p), "run-*"))
	if err != nil || len(dirs) != 1 {
		p.t.Fatalf("want one diagnostic run, got %d (%v)", len(dirs), err)
	}
	dir := dirs[0]
	if !strings.Contains(screen, startupLogHint+" "+strconv.Quote(dir)) {
		p.t.Fatal("missing diagnostic path after exit")
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
		p.t.Fatal("diagnostic directory must have mode 0700", err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil || len(files) == 0 {
		p.t.Fatal("missing diagnostic files", err)
	}
	linePattern := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T[0-9:.]+Z \+\d+ms [a-z_.]+(?: [a-z_]+=(?:[a-z_]+|-?\d+))*$`)
	markers = append(markers, p.dir, "draft-fixture")
	for _, file := range files {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
			p.t.Fatal("diagnostic file must have mode 0600", err)
		}
		log := diagnosticFile(p.t, file)
		for i, marker := range markers {
			if strings.Contains(log, marker) {
				p.t.Errorf("private test marker %d appeared in %s", i, filepath.Base(file))
			}
		}
		for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
			if !linePattern.MatchString(line) {
				p.t.Errorf("unexpected diagnostic line format in %s", filepath.Base(file))
			}
		}
	}
	return dir
}

func diagnosticFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func singleDiagnosticFile(t *testing.T, dir, role string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, role+"-*.log"))
	if err != nil || len(files) != 1 {
		t.Fatalf("want one %s log, got %d (%v)", role, len(files), err)
	}
	return diagnosticFile(t, files[0])
}

func requireDiagnosticEvents(t *testing.T, log string, events ...string) {
	t.Helper()
	for _, event := range events {
		if !strings.Contains(log, " "+event) && !strings.Contains(log, "."+event) {
			t.Errorf("missing diagnostic event %q", event)
		}
	}
}

func TestStartupDiagnosticsPTY(t *testing.T) {
	const prompt = "private-prompt-marker"
	const reply = "private-response-marker"
	const system = "private-system-marker"
	const env = "private-environment-token-marker"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		draftPTYReply(w, reply)
	}))
	defer backend.Close()
	p := newDraftTabPTY(t, backend.URL)
	p.env = append(p.env, "OPENAI_API_KEY="+env)
	startDiagnosticPTY(p, "--system-prompt", system)
	if strings.Contains(p.waitText("draft-fixture"), startupLogHint) {
		t.Fatal("diagnostic path appeared inside the live TUI")
	}
	p.keys("i")
	p.typeText(prompt)
	p.keys("Enter")
	p.waitText(reply)
	p.typeText(":quit")
	p.keys("Enter")
	dir := diagnosticRun(p, "0", prompt, reply, system, env, backend.URL)
	host := singleDiagnosticFile(t, dir, "host")
	requireDiagnosticEvents(t, host, "process.start pid=", "config.load result=ok", "process.exit code=0")
	child := singleDiagnosticFile(t, dir, "child")
	requireDiagnosticEvents(t, child, "process.start pid=", "session.select result=ok", "ui.ready result=ok", "process.exit code=0")
	_, childStart, _ := strings.Cut(child, " process.start ")
	childPID, _, _ := strings.Cut(childStart, "\n")
	requireDiagnosticEvents(t, host, "child.spawned "+childPID, "child.exit "+childPID+" result=ok")
}

func TestStartupDiagnosticsFailuresPTY(t *testing.T) {
	t.Run("child", func(t *testing.T) {
		p := newDraftTabPTY(t, "http://127.0.0.1:1")
		override := filepath.Join(p.work, "private-system-file")
		p.write(override, "private-system-content\x00")
		startDiagnosticPTY(p, "--append-system-prompt", override)
		p.waitText("Tab process exited")
		p.keys("M-q")
		dir := diagnosticRun(p, "0", "private-system-file", "private-system-content", "UTF-8 text")
		child := singleDiagnosticFile(t, dir, "child")
		host := singleDiagnosticFile(t, dir, "host")
		requireDiagnosticEvents(t, child, "startup.system_override result=error", "process.exit code=2")
		requireDiagnosticEvents(t, host, "child.exit pid=", "result=process_failed exit_code=2")
	})
	t.Run("credentialed_endpoint", func(t *testing.T) {
		p := newDraftTabPTY(t, "http://127.0.0.1:1")
		const credential = "private-url-credential-marker"
		const endpoint = "http://private-user:" + credential + "@127.0.0.1:1/v1/chat/completions?private-query"
		startDiagnosticPTY(p, "--endpoint", endpoint)
		dir := diagnosticRun(p, "1", endpoint, "private-user", credential, "private-query")
		requireDiagnosticEvents(t, singleDiagnosticFile(t, dir, "host"), "config.load result=error", "process.exit code=1")
	})
	t.Run("unavailable", func(t *testing.T) {
		p := newDraftTabPTY(t, "http://127.0.0.1:1")
		if err := os.MkdirAll(filepath.Dir(diagnosticBase(p)), 0700); err != nil {
			t.Fatal(err)
		}
		p.write(diagnosticBase(p), "blocked")
		startDiagnosticPTY(p)
		if strings.Contains(p.waitText("draft-fixture"), "Hoshi startup log") {
			t.Fatal("log failure interrupted the live TUI")
		}
		p.keys("M-q")
		if !strings.Contains(p.waitText("PTY-EXIT=0"), "Hoshi startup log unavailable") {
			t.Fatal("missing log failure message after exit")
		}
	})
}
