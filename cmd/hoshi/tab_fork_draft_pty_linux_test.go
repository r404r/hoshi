//go:build linux

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/pimsg"
	pisession "github.com/iamcheyan/hoshi/internal/session"
)

func TestForkDraftTabsPTY(t *testing.T) {
	type request struct {
		Messages []struct {
			Role, Content string
		}
	}
	isHandoff := func(r request) bool {
		return len(r.Messages) > 0 && strings.Contains(r.Messages[0].Content, "Summarize session handoffs")
	}
	requests := make(chan request, 20)
	parentGate := make(chan struct{})
	releaseParent := sync.OnceFunc(func() { close(parentGate) })
	var failHandoff atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var q request
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		requests <- q
		if isHandoff(q) {
			if failHandoff.Swap(false) {
				http.Error(w, "fixture handoff failure", http.StatusBadRequest)
				return
			}
			draftPTYReply(w, "fixture-handoff-context")
			return
		}
		if len(q.Messages) > 0 && q.Messages[len(q.Messages)-1].Content == "parent-checkpoint-one" {
			<-parentGate
		}
		draftPTYReply(w, "fixture-fork-reply")
	}))
	defer backend.Close()
	defer releaseParent()
	p := newDraftTabPTY(t, backend.URL)
	awaitRequest := func() request {
		t.Helper()
		select {
		case q := <-requests:
			return q
		case <-time.After(8 * time.Second):
			t.Fatalf("no model request: %s", p.mustRun("capture-pane", "-p"))
			return request{}
		}
	}
	awaitHandoff := func(included, excluded string) {
		t.Helper()
		q := awaitRequest()
		if !isHandoff(q) {
			t.Fatalf("expected handoff, got %+v", q)
		}
		text := q.Messages[len(q.Messages)-1].Content
		if !strings.Contains(text, included) || (excluded != "" && strings.Contains(text, excluded)) {
			t.Fatalf("handoff used the wrong checkpoint: %s", text)
		}
	}
	awaitPrompt := func(want string, hasHandoff bool) {
		t.Helper()
		q := awaitRequest()
		if isHandoff(q) || len(q.Messages) == 0 || q.Messages[len(q.Messages)-1].Content != want {
			t.Fatalf("expected prompt %q, got %+v", want, q)
		}
		handoffs := 0
		for _, m := range q.Messages {
			if strings.Contains(m.Content, "fixture-handoff-context") {
				handoffs++
			}
		}
		if hasHandoff && handoffs != 1 || !hasHandoff && handoffs != 0 {
			t.Fatalf("prompt %q received %d handoffs", want, handoffs)
		}
	}
	assertGit := func(count int) {
		t.Helper()
		if refs, worktrees := p.refs(), p.worktrees(); strings.Count(refs, "hoshi/fork-") != count || strings.Count(worktrees, "\nworktree ") != count {
			t.Fatalf("want %d fork resources, got refs %q, worktrees %q", count, refs, worktrees)
		}
	}
	assertQuiet := func() {
		t.Helper()
		select {
		case q := <-requests:
			t.Fatalf("unexpected model request: %+v", q)
		default:
		}
	}
	submit := func(text string) {
		t.Helper()
		p.keys("i")
		p.typeText(text)
		p.keys("Enter")
	}
	command := func(text string) {
		t.Helper()
		p.typeText(":" + text)
		p.keys("Enter")
	}
	waitDraft := func() {
		p.waitScreen("fork draft", func(s string) bool {
			return strings.Contains(s, "Fork") && strings.Contains(s, "›") && !strings.Contains(s, "fixture-fork-reply")
		})
	}

	p.start()
	// Give the host time to reap all fork children before TempDir cleanup.
	// The earlier kill-server cleanup remains a fallback on failure.
	t.Cleanup(p.stop)
	submit("parent-checkpoint-one")
	awaitPrompt("parent-checkpoint-one", false)
	p.keys("M-f")
	waitDraft()
	assertGit(0)
	assertQuiet()
	// Keep a shared turn lock across both replies. The exclusive pin worker
	// must not determine the fork leaf by when it happens to run.
	t.Setenv("XDG_STATE_HOME", filepath.Join(p.dir, "home", "state"))
	unlock, err := tabWorkspaceLock(t.Context(), p.work, false)
	if err != nil {
		t.Fatal(err)
	}
	releasePin := sync.OnceFunc(unlock)
	defer releasePin()
	releaseParent()
	p.keys("M-Left")
	p.waitText("fixture-fork-reply")
	submit("later-parent-message")
	awaitPrompt("later-parent-message", false)
	p.waitScreen("second parent reply", func(s string) bool { return strings.Count(s, "fixture-fork-reply") == 2 })
	releasePin()
	p.keys("M-Right")
	waitDraft()
	assertGit(0)
	assertQuiet()

	failHandoff.Store(true)
	submit("alt-fork-first-prompt")
	awaitHandoff("parent-checkpoint-one", "later-parent-message")
	p.waitText("Draft kept for retry")
	failed := p.worktrees()
	assertGit(1)
	assertQuiet()
	p.keys("i", "Enter")
	awaitHandoff("parent-checkpoint-one", "later-parent-message")
	awaitPrompt("alt-fork-first-prompt", true)
	p.waitText("fixture-fork-reply")
	if p.worktrees() != failed {
		t.Fatal("retry changed the fork worktree")
	}
	assertGit(1)

	p.keys("M-Left")
	command("tabfork")
	waitDraft()
	assertGit(1)
	assertQuiet()
	p.waitScreen("second fork editor", func(s string) bool {
		return strings.Count(strings.SplitN(s, "\n", 2)[0], "Fork") == 2 && strings.Contains(s, "›") && !strings.Contains(s, "fixture-fork-reply")
	})
	submit("command-fork-first-prompt")
	awaitHandoff("later-parent-message", "alt-fork-first-prompt")
	awaitPrompt("command-fork-first-prompt", true)
	p.waitText("fixture-fork-reply")
	assertGit(2)

	// Pick a historical session in the real reader, then append to that source
	// before submitting. The selected leaf, including external Pi, stays fixed.
	external, err := pisession.Create(p.work, p.sessions)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = external.AppendSessionInfo("historical-fork-choice"); err != nil {
		t.Fatal(err)
	}
	if _, err = external.AppendModelChange("openai", "draft-fixture"); err != nil {
		t.Fatal(err)
	}
	_, err = external.AppendMessage(pimsg.UserMessage("historical-goal", nil, time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	command("resume --all")
	p.waitText("historical-fork-choice")
	p.typeText("historical-fork-choice")
	p.keys("C-t")
	waitDraft()
	if _, err = external.AppendMessage(pimsg.UserMessage("after-historical-selection", nil, time.Now().UnixMilli())); err != nil {
		t.Fatal(err)
	}
	assertGit(2)
	assertQuiet()
	p.waitScreen("historical fork editor", func(s string) bool {
		return strings.Count(strings.SplitN(s, "\n", 2)[0], "Fork") == 3 && strings.Contains(s, "›") && !strings.Contains(s, "fixture-fork-reply")
	})
	submit("historical-fork-first-prompt")
	awaitHandoff("historical-goal", "after-historical-selection")
	awaitPrompt("historical-fork-first-prompt", true)
	// The final text delta can precede DONE. Wait for the empty composer,
	// not the prompt marker in the transcript, before typing the task once.
	p.waitScreen("historical fork ready for command", func(screen string) bool {
		if !strings.Contains(screen, "fixture-fork-reply") {
			return false
		}
		for _, line := range strings.Split(screen, "\n") {
			if strings.TrimSpace(line) == "›" {
				return true
			}
		}
		return false
	})
	assertGit(3)

	const task = `--help @missing "keep these quotes"`
	failHandoff.Store(true)
	command("tabfork " + task)
	awaitHandoff("historical-fork-first-prompt", "after-historical-selection")
	p.waitText("failed")
	taskFailed := p.worktrees()
	assertGit(4)
	assertQuiet()
	p.keys("M-r")
	awaitHandoff("historical-fork-first-prompt", "after-historical-selection")
	awaitPrompt(task, true)
	p.waitText("fixture-fork-reply")
	taskTab := p.waitSession(task)
	if taskFailed != p.worktrees() {
		t.Fatal("eager fork retry created another snapshot")
	}
	assertGit(4)
	assertQuiet()

	p.keys("M-Left")
	p.waitText("historical-fork-first-prompt")
	p.keys("M-Right")
	p.waitScreen("back on task fork", func(s string) bool {
		return strings.Contains(s, "fixture-fork-reply") && !strings.Contains(s, "historical-fork-first-prompt")
	})
	// Let the previous child finish returning control to its composer before opening the reader.
	time.Sleep(200 * time.Millisecond)
	p.keys("Escape")
	time.Sleep(100 * time.Millisecond)
	p.keys("Space")
	p.waitText("SPC · Commands")
	p.keys("Escape", "i")
	p.typeText("resumed-task-tab-prompt")
	p.waitText("resumed-task-tab-prompt")
	p.keys("Enter")
	awaitPrompt("resumed-task-tab-prompt", true)
	if resumed := p.waitSession("resumed-task-tab-prompt"); resumed.Path != taskTab.Path {
		t.Fatal("switched fork started another session")
	}
	assertGit(4)
	assertQuiet()
}
