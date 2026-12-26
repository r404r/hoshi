package main

import (
	"context"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/tabs"
	"github.com/iamcheyan/hoshi/internal/tabstate"
)

func TestTabOneShotAndStatus(t *testing.T) {
	root := t.TempDir()
	st := tabstate.NewWindow(root)
	tab := tabstate.Tab{Worktree: root, Settings: tabstate.Settings{Harness: store.HarnessReadOnly}}
	if err := st.Add(&tab); err != nil {
		t.Fatal(err)
	}
	c := &tabController{state: st, tasks: map[string]string{tab.ID: "one"}}
	if c.takeTask(tab.ID) != "one" || c.takeTask(tab.ID) != "" {
		t.Fatal("task replayed or lost")
	}
	c.event(tabEvent{Action: "status", ID: tab.ID, Status: "idle", Settings: tabstate.Settings{Model: "other"}})
	got, _ := c.lookup(tab.ID)
	if got.Settings.Model != "other" || got.Settings.Harness != store.HarnessReadOnly {
		t.Fatal(got.Settings)
	}
	c.event(tabEvent{Action: "status", ID: tab.ID, Settings: tabstate.Settings{Harness: store.HarnessChat}})
	got, _ = c.lookup(tab.ID)
	if got.Settings.Model != "other" || got.Settings.Harness != store.HarnessChat {
		t.Fatal(got.Settings)
	}
}

// Run the normal configuration resolver inside a real tab child process.
func TestTabHarnessChildProcess(t *testing.T) {
	result := os.Getenv("HOSHI_TEST_TAB_HARNESS_RESULT")
	if result == "" {
		t.Skip("tab child helper")
	}
	i := slices.Index(os.Args, "--")
	if i < 0 {
		t.Fatal("missing child CLI arguments")
	}
	flags := flag.NewFlagSet("tab-child", flag.ContinueOnError)
	var opt store.Options
	flags.StringVar(&opt.Harness, "harness", "", "")
	flags.String("session", "", "")
	flags.String("theme", "", "")
	flags.String("model", "", "")
	if err := flags.Parse(os.Args[i+1:]); err != nil {
		t.Fatal(err)
	}
	cfg, err := store.Load(opt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(result, []byte(cfg.Harness), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTabForkPinsParentHarnessDespiteOtherTabPreferences(t *testing.T) {
	setTestHome(t, t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	result := filepath.Join(t.TempDir(), "child-harness")
	t.Setenv("HOSHI_TEST_TAB_HARNESS_RESULT", result)
	root := t.TempDir()
	t.Chdir(root)
	for _, args := range [][]string{
		{"init"}, {"-c", "user.name=Tab Test", "-c", "user.email=tab@example.com", "commit", "--allow-empty", "-m", "initial"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	cfg, err := store.Load(store.Options{Harness: store.HarnessReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	base := &app{cfg: cfg, session: store.Session{Model: "test-model"}}
	st := tabstate.NewWindow(root)
	parent := tabstate.Tab{Name: "A", Worktree: root, Settings: tabstate.Settings{Model: base.session.Model}}
	if err := st.Add(&parent); err != nil {
		t.Fatal(err)
	}
	other := tabstate.Tab{Name: "B", Worktree: root, Settings: parent.Settings}
	if err := st.Add(&other); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c := &tabController{
		state: st, root: root, ctx: ctx, sourceApp: base, exe: os.Args[0],
		args:     []string{"-test.run=^TestTabHarnessChildProcess$", "--", "--harness=full"},
		sessions: map[string]*tabs.Session{}, initializing: map[string]context.CancelFunc{}, messages: map[string]string{},
	}
	t.Cleanup(func() {
		cancel()
		c.workers.Wait()
		for _, child := range c.sessions {
			_ = child.Close()
		}
	})
	// A reports its effective readonly mode. B then changes shared preferences
	// to full before A forks; the host's original CLI also contains full.
	c.event(tabEvent{Action: "status", ID: parent.ID, Settings: tabstate.Settings{Model: base.session.Model, Harness: store.HarnessReadOnly}})
	c.event(tabEvent{Action: "status", ID: other.ID, Settings: tabstate.Settings{Model: base.session.Model, Harness: store.HarnessFull}})
	prefs := store.Store{Root: cfg.StateDir, Enabled: true}
	if err := prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
		p.Harness = store.HarnessFull
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	global, err := store.Load(store.Options{})
	if err != nil || global.Harness != store.HarnessFull {
		t.Fatalf("global preference was not full: %q, %v", global.Harness, err)
	}
	c.event(tabEvent{Action: "fork", ID: parent.ID})
	c.workers.Wait()
	childTab, err := c.lookup(c.active)
	if err != nil {
		t.Fatal(err)
	}
	if childTab.ParentTab != parent.ID || childTab.Settings.Harness != store.HarnessReadOnly {
		t.Fatalf("fork did not inherit A's harness: %+v", childTab)
	}
	child := c.sessions[childTab.ID]
	if child == nil {
		t.Fatalf("fork child did not launch: %s", childTab.LastError)
	}
	select {
	case err := <-child.Done:
		if err != nil {
			t.Fatalf("child failed: %v: %s", err, child.Render())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	got, err := os.ReadFile(result)
	if err != nil || string(got) != store.HarnessReadOnly {
		t.Fatalf("child harness = %q, err = %v; want readonly", got, err)
	}
}

func TestForkPinsFirstFinishedTurnBeforeWorker(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_STATE_HOME", root)
	for _, end := range []string{"idle", "failed"} {
		t.Run(end, func(t *testing.T) {
			// Register real drafts but do not launch a PTY. Hold the worker until both turns finish.
			c := &tabController{state: tabstate.NewWindow(root), closing: true}
			parent := tabstate.Tab{Worktree: root, SessionPath: "parent", Leaf: "start", Status: tabstate.StatusRunning}
			if err := c.state.Add(&parent); err != nil {
				t.Fatal(err)
			}
			id := c.create(tabEvent{ID: parent.ID}, true)
			history := c.create(tabEvent{ID: parent.ID, Path: "parent", Leaf: "start", Checkpoint: true}, true)
			draft, err := c.lookup(id)
			if err != nil {
				t.Fatal(err)
			}
			gate := make(chan struct{})
			done := make(chan error, 1)
			go func() { <-gate; done <- c.pinParentCheckpoint(t.Context(), &draft) }()
			report := func(status, leaf string) {
				c.event(tabEvent{ID: parent.ID, Action: "status", Status: status, Path: "parent", Leaf: leaf})
			}
			report("waiting", "partial")
			report("running", "partial")
			report(end, "first")
			report("running", "first")
			report("idle", "second")
			close(gate)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if draft.ParentLeaf != "first" {
				t.Errorf("late worker got %q", draft.ParentLeaf)
			}
			saved, err := c.lookup(id)
			if err != nil || saved.ParentSession != "parent" || saved.ParentLeaf != "first" || saved.CheckpointTab != "" {
				t.Fatalf("saved checkpoint: %+v %v", saved, err)
			}
			if h, err := c.lookup(history); err != nil || h.ParentLeaf != "start" || h.CheckpointTab != "" {
				t.Fatalf("historical checkpoint changed: %+v %v", h, err)
			}
		})
	}
}
