package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/startupdiag"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/tabs"
	"github.com/iamcheyan/hoshi/internal/tabstate"
	"github.com/iamcheyan/hoshi/internal/theme"
	"github.com/iamcheyan/hoshi/internal/workspace"
)

// Child processes report metadata and request actions through a loopback endpoint
// protected by a per-host random bearer token. Explicit fork tasks may be sent
// through this channel alongside session metadata.
type tabEvent struct {
	Task       string            `json:"task,omitempty"`
	Settings   tabstate.Settings `json:"settings,omitempty"`
	ID         string            `json:"id"`
	Action     string            `json:"action"`
	Path       string            `json:"path,omitempty"`
	Leaf       string            `json:"leaf,omitempty"`
	Status     string            `json:"status,omitempty"`
	Icon       string            `json:"icon,omitempty"`
	Title      string            `json:"title,omitempty"`
	Checkpoint bool              `json:"checkpoint,omitempty"`
}

type tabController struct {
	mu             sync.Mutex
	themeMu        sync.Mutex
	themeFiles     *theme.Watcher
	themeVersion   uint64
	themeName      string
	relativeNumber bool
	workers        sync.WaitGroup
	closing        bool
	state          *tabstate.Store
	root           string
	args           []string
	exe            string
	sessions       map[string]*tabs.Session
	tasks          map[string]string
	initializing   map[string]context.CancelFunc
	messages       map[string]string
	active         string
	width, height  int
	quit, showList bool
	closeID        string
	ctx            context.Context
	addr, token    string
	events         chan tabEvent
	sourceApp      *app
	startupLog     *startupdiag.Log
}

func tabEnabled() bool {
	return os.Getenv("HOSHI_TAB_ENDPOINT") != "" && os.Getenv("HOSHI_TAB_TOKEN") != "" && os.Getenv("HOSHI_TAB_ID") != ""
}
func postTabEvent(ctx context.Context, ev tabEvent) (*http.Response, error) {
	if !tabEnabled() {
		return nil, errors.New("tab host is unavailable")
	}
	ev.ID = os.Getenv("HOSHI_TAB_ID")
	b, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+os.Getenv("HOSHI_TAB_ENDPOINT")+"/event", strings.NewReader(string(b)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("HOSHI_TAB_TOKEN"))
	req.Header.Set("Content-Type", "application/json")
	return http.DefaultClient.Do(req)
}
func sendTabEvent(ev tabEvent) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := postTabEvent(ctx, ev)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("tab host rejected request (%s)", res.Status)
	}
	return nil
}
func (a *app) tabAction(action string, source *store.Session, checkpoint bool) error {
	ev := tabEvent{Action: action, Checkpoint: checkpoint}
	if source != nil {
		ev.Path = source.ListPath
		if source.Pi != nil {
			ev.Path = source.Pi.Path()
			ev.Leaf = source.Pi.LeafID()
		}
	}
	return sendTabEvent(ev)
}
func (a *app) tabReport(status string) {
	if !tabEnabled() {
		return
	}
	ev := tabEvent{Action: "status", Status: status, Settings: a.tabSettings()}
	if a.tabDraft {
		ev.Status = "draft"
		_ = sendTabEvent(ev)
		return
	}
	if status == "idle" && a.session.Pi != nil && !a.session.ExternalPi {
		_ = a.session.Pi.SaveEmpty()
	}
	ev.Path = a.session.ListPath
	if a.session.Pi != nil {
		ev.Path = a.session.Pi.Path()
		ev.Leaf = a.session.Pi.LeafID()
	}
	_ = sendTabEvent(ev)
}

func (c *tabController) TabBarMode() string {
	if c.sourceApp == nil {
		return "auto"
	}
	return c.sourceApp.tabBarMode()
}

func (c *tabController) Views() ([]tabs.View, string) {
	ts, _ := c.state.List(true)
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]tabs.View, 0, len(ts))
	for _, t := range ts {
		out = append(out, tabs.View{ID: t.ID, Name: t.Name, Icon: t.Icon, Status: string(t.Status), Open: t.Open, Fork: t.Fork, Session: c.sessions[t.ID], Message: c.messages[t.ID]})
	}
	return out, c.active
}
func (c *tabController) HasBackgroundWork() bool {
	ts, err := c.state.List(true)
	if err != nil {
		// An unreadable state must not silently terminate potentially active work.
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range ts {
		// Restoring a transcript without a submitted task must remain cancellable.
		if t.Status == tabstate.StatusInitializing && t.SessionPath != "" && c.tasks[t.ID] == "" {
			continue
		}
		if (t.Status == tabstate.StatusInitializing || t.Status == tabstate.StatusRunning || t.Status == tabstate.StatusWaiting) && (c.sessions[t.ID] != nil || c.initializing[t.ID] != nil) {
			return true
		}
	}
	return false
}

func (c *tabController) Resize(w, h int) {
	c.mu.Lock()
	c.width, c.height = w, h
	sessions := make([]*tabs.Session, 0, len(c.sessions))
	for _, s := range c.sessions {
		sessions = append(sessions, s)
	}
	c.mu.Unlock()
	for _, s := range sessions {
		_ = s.Resize(w, h)
	}
}
func (c *tabController) TakeList() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.showList
	c.showList = false
	return v
}
func (c *tabController) TakeClose() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.closeID
	c.closeID = ""
	return id
}
func (c *tabController) Tick() bool {
	c.pollThemeFiles()
	for {
		select {
		case ev := <-c.events:
			c.event(ev)
		default:
			goto done
		}
	}
done:
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, s := range c.sessions {
		select {
		case err, ok := <-s.Done:
			if !ok {
				err = s.ExitError()
			}
			if c.startupLog != nil {
				c.startupLog.ProcessExit("host.child.exit", s.Cmd.Process.Pid, err)
			}
			if err != nil || ok {
				if err != nil {
					c.messages[id] = "Tab process exited: " + err.Error()
				}
				_ = c.state.Update(id, func(t *tabstate.Tab) error {
					if err != nil {
						t.Status = tabstate.StatusInterrupted
						t.LastError = "Tab process exited"
					} else {
						t.Status = tabstate.StatusIdle
					}
					return nil
				})
			}
			delete(c.sessions, id)
			if err == nil {
				// A clean child exit is an explicit exit from that tab. Closed
				// background tabs must not cause the host itself to quit.
				tab, lookupErr := c.lookup(id)
				if lookupErr == nil && tab.Open && c.state.Close(id) == nil {
					open, listErr := c.state.List(false)
					if listErr == nil {
						if len(open) == 0 {
							c.active = ""
							c.quit = true
						} else if c.active == id {
							c.active = open[0].ID
							_ = c.state.Select(c.active)
						}
					}
				}
			}
		default:
		}
	}
	return c.quit
}
func (c *tabController) event(ev tabEvent) {
	if ev.Action == "status" {
		c.mu.Lock()
		defer c.mu.Unlock()
		_ = c.state.Update(ev.ID, func(t *tabstate.Tab) error {
			harness := t.Settings.Harness
			if store.ValidHarness(ev.Settings.Harness) {
				harness = ev.Settings.Harness
			}
			if ev.Settings.Model != "" {
				t.Settings = ev.Settings
			}
			t.Settings.Harness = harness
			switch ev.Status {
			case "draft":
				if t.Status == tabstate.StatusInitializing && t.SessionPath == "" {
					t.Status = tabstate.StatusIdle
				}
				return nil
			case "idle":
				t.Status = tabstate.StatusIdle
			case "running":
				t.Status = tabstate.StatusRunning
			case "waiting":
				t.Status = tabstate.StatusWaiting
			case "failed":
				t.Status = tabstate.StatusFailed
			}
			if ev.Path != "" {
				t.SessionPath, t.Leaf = ev.Path, ev.Leaf
			}
			return nil
		})
		return
	}
	switch ev.Action {
	case "theme":
		c.setTabTheme(ev.Status)
	case "title":
		_ = c.state.Update(ev.ID, func(t *tabstate.Tab) error {
			if title := strings.TrimSpace(ev.Title); title != "" {
				t.Name = title
			}
			if tabstate.IconGlyph(ev.Icon) != "" {
				t.Icon = ev.Icon
			}
			return nil
		})
	case "fork", "new":
		c.create(ev, ev.Action == "fork")
	case "first", "last", "prev", "next":
		if target := c.relativeTab(ev.Action, ev.ID); target != "" {
			c.action("select", target, "", "")
		}
	case "list":
		c.Action("list", ev.ID)
	case "close":
		c.mu.Lock()
		c.closeID = ev.ID
		c.mu.Unlock()
	case "diff":
		c.action(ev.Action, ev.ID, ev.Path, ev.Leaf)
	}
}

func (c *tabController) relativeTab(action, from string) string {
	open, err := c.state.List(false)
	if err != nil || len(open) == 0 {
		return ""
	}
	index := 0
	for i, t := range open {
		if t.ID == from {
			index = i
			break
		}
	}
	switch action {
	case "first":
		index = 0
	case "last":
		index = len(open) - 1
	case "prev":
		index = (index + len(open) - 1) % len(open)
	case "next":
		index = (index + 1) % len(open)
	}
	return open[index].ID
}

func (c *tabController) Action(action, id string) { c.action(action, id, "", "") }
func (c *tabController) action(action, id, path, leaf string) {
	switch action {
	case "first", "last", "prev", "next":
		open, err := c.state.List(false)
		if err != nil || len(open) == 0 {
			return
		}
		c.mu.Lock()
		active := c.active
		c.mu.Unlock()
		index := 0
		for i := range open {
			if open[i].ID == active {
				index = i
				break
			}
		}
		switch action {
		case "first":
			index = 0
		case "last":
			index = len(open) - 1
		case "prev":
			index = (index + len(open) - 1) % len(open)
		case "next":
			index = (index + 1) % len(open)
		}
		c.action("select", open[index].ID, "", "")
	case "select":
		if err := c.state.Reopen(id); err != nil {
			c.setMessage(id, err.Error())
			return
		}
		if err := c.state.Select(id); err != nil {
			c.setMessage(id, err.Error())
			return
		}
		c.mu.Lock()
		c.active = id
		running := c.sessions[id] != nil || c.initializing[id] != nil
		c.mu.Unlock()
		if !running {
			if err := c.launch(id); err != nil {
				c.setMessage(id, err.Error())
				return
			}
			_ = c.state.Update(id, func(t *tabstate.Tab) error { t.Status = tabstate.StatusIdle; t.LastError = ""; return nil })
		}
	case "new", "fork":
		c.create(tabEvent{ID: id, Path: path, Leaf: leaf}, action == "fork")
	case "list":
		c.mu.Lock()
		c.showList = true
		c.mu.Unlock()
	case "dismiss":
		c.mu.Lock()
		delete(c.messages, id)
		c.mu.Unlock()
	case "close-stop":
		c.action("close", id, "", "")
		c.action("stop", id, "", "")
	case "close":
		_ = c.state.Close(id)
		ts, _ := c.state.List(false)
		c.mu.Lock()
		if len(ts) == 0 {
			c.quit = true
		}
		if c.active == id {
			c.active = ""
			if len(ts) > 0 {
				c.active = ts[0].ID
				_ = c.state.Select(c.active)
			}
		}
		c.mu.Unlock()
	case "stop":
		c.mu.Lock()
		s := c.sessions[id]
		if cancel := c.initializing[id]; cancel != nil {
			cancel()
		}
		c.mu.Unlock()
		if s != nil {
			c.startWorker(func() { _ = s.Close() })
		}
	case "retry":
		c.retry(id)
	case "diff":
		c.startWorker(func() { c.diff(id) })
	case "quit":
		c.mu.Lock()
		c.quit = true
		c.mu.Unlock()
	}
}
func (c *tabController) lookup(id string) (tabstate.Tab, error) {
	ts, err := c.state.List(true)
	if err != nil {
		return tabstate.Tab{}, err
	}
	for _, t := range ts {
		if t.ID == id {
			return t, nil
		}
	}
	return tabstate.Tab{}, tabstate.ErrNotFound
}
func (c *tabController) startWorker(fn func()) bool {
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return false
	}
	c.workers.Add(1)
	c.mu.Unlock()
	go func() { defer c.workers.Done(); fn() }()
	return true
}

func (c *tabController) setMessage(id, message string) {
	c.mu.Lock()
	c.messages[id] = message
	c.mu.Unlock()
}

func (c *tabController) initialize(id string, run func(context.Context) error) {
	c.mu.Lock()
	if c.closing || c.initializing[id] != nil || c.sessions[id] != nil {
		c.mu.Unlock()
		return
	}
	began := time.Now()
	if err := c.state.Update(id, func(t *tabstate.Tab) error {
		t.Status, t.LastError = tabstate.StatusInitializing, ""
		return nil
	}); err != nil {
		c.startupLog.Result("host.child.mark_initializing", began, err)
		c.messages[id] = err.Error()
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(c.ctx)
	c.initializing[id] = cancel
	c.workers.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.workers.Done()
		defer cancel()
		c.startupLog.Event("host.child.initialize.begin")
		err := run(ctx)
		c.startupLog.Result("host.child.initialize.end", began, err)
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.initializing, id)
		if err == nil {
			delete(c.messages, id)
			return
		}
		status := tabstate.StatusFailed
		if ctx.Err() != nil {
			status = tabstate.StatusInterrupted
		}
		_ = c.state.Update(id, func(t *tabstate.Tab) error {
			t.Status, t.LastError = status, err.Error()
			return nil
		})
		c.messages[id] = err.Error()
	}()
}

// takeTask consumes a one-shot task with c.mu held.
func (c *tabController) takeTask(id string) string {
	task := c.tasks[id]
	delete(c.tasks, id)
	return task
}

func (c *tabController) create(event tabEvent, fork bool) string {
	pending := c.registerTab(event, fork)
	if pending == "" {
		return ""
	}
	c.initialize(pending, func(ctx context.Context) error { return c.launchWithContext(ctx, pending, true) })
	return pending
}

// A finishing status cannot slip between reading the parent and registering its draft.
func (c *tabController) registerTab(event tabEvent, fork bool) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, path, leaf := event.ID, event.Path, event.Leaf
	task := strings.TrimSpace(event.Task)
	var parent tabstate.Tab
	var err error
	if id == "" {
		parent = tabstate.Tab{Name: "Main", Worktree: c.root, Settings: tabstate.Settings{Provider: piProviderForSettings(c.sourceApp.cfg), Model: c.sourceApp.session.Model, Harness: c.sourceApp.harnessMode()}}
	} else {
		parent, err = c.lookup(id)
		if err != nil {
			return ""
		}
	}
	// Legacy metadata may use an explicit host CLI authorization, but must
	// never inherit another tab's shared runtime preferences.
	if !store.ValidHarness(parent.Settings.Harness) {
		parent.Settings.Harness = tabStartupHarness(c.args)
	}
	historical := event.Checkpoint || path != "" && (path != parent.SessionPath || leaf != parent.Leaf)
	parentDraft := parent.DraftSource != "" && parent.SessionPath == ""
	sourceDir := parent.Worktree
	if parentDraft {
		sourceDir = parent.DraftSource
	}
	if sourceDir == "" {
		sourceDir = c.root
	}
	if path == "" {
		path, leaf = parent.SessionPath, parent.Leaf
		if fork && parentDraft && parent.Fork {
			path, leaf = parent.ParentSession, parent.ParentLeaf
		}
	}
	if !fork {
		path, leaf = "", ""
	}
	pending := tabstate.Tab{Name: "New", ParentTab: id, ParentSession: path, ParentLeaf: leaf, DraftSource: sourceDir, Settings: parent.Settings, Fork: fork, Status: tabstate.StatusInitializing}
	pending.Icon = tabstate.RandomIcon(byte(time.Now().UnixNano()))
	if !fork {
		// New sessions use the parent's checkout; only explicit forks snapshot it.
		pending.Worktree = sourceDir
	}
	if fork {
		pending.Name = "Fork"
		if !historical {
			if parentDraft {
				pending.CheckpointTab = parent.CheckpointTab
			} else if parent.Status == tabstate.StatusRunning || parent.Status == tabstate.StatusWaiting {
				pending.CheckpointTab = id
			}
		}
	}
	if err = c.state.Add(&pending); err != nil {
		return ""
	}
	c.active = pending.ID
	if task != "" {
		if c.tasks == nil {
			c.tasks = make(map[string]string)
		}
		c.tasks[pending.ID] = task
	}
	return pending.ID
}
func (c *tabController) sessionDir(worktree string) string {
	for i := 0; i < len(c.args); i++ {
		arg := c.args[i]
		if strings.HasPrefix(arg, "--session-dir=") || strings.HasPrefix(arg, "-session-dir=") {
			return strings.SplitN(arg, "=", 2)[1]
		}
		if (arg == "--session-dir" || arg == "-session-dir") && i+1 < len(c.args) {
			return c.args[i+1]
		}
	}
	return hoshiSessionDirForTab(worktree)
}
func hoshiSessionDirForTab(dir string) string { return pisession.DefaultDir(dir, "") }

// tabStartupHarness reads only explicit CLI authorization. In particular, it
// does not reload mutable runtime preferences when restoring legacy tabs.
func tabStartupHarness(args []string) string {
	harness := store.HarnessReadOnly
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		flag, value, assigned := strings.Cut(args[i], "=")
		switch strings.TrimLeft(flag, "-") {
		case "config", "provider", "endpoint", "region", "profile", "model", "thinking", "style", "theme",
			"harness", "response-timeout", "lang", "prompt", "p", "stdin", "max-input-tokens",
			"max-output-tokens", "session", "fork", "session-id", "session-dir", "name", "n", "export", "system-prompt", "append-system-prompt":
			if !assigned && i+1 < len(args) {
				i++
				value = args[i]
			}
		default:
			continue
		}
		if (flag == "--harness" || flag == "-harness") && store.ValidHarness(value) {
			harness = value
		}
	}
	return harness
}

func (c *tabController) launch(id string) error { return c.launchWithContext(c.ctx, id, true) }

func (c *tabController) launchStartup(t tabstate.Tab) {
	// Keep the window responsive while the child PTY starts.
	c.initialize(t.ID, func(ctx context.Context) error {
		if t.DraftSource == "" && t.SessionPath == "" && t.Worktree == c.root {
			if _, err := c.preparePendingTab(ctx, t); err != nil {
				return err
			}
		}
		return c.launchWithContext(ctx, t.ID, false)
	})
}

func (c *tabController) launchWithContext(ctx context.Context, id string, internal bool) error {
	t, err := c.lookup(id)
	if err != nil {
		return err
	}
	if t.DraftSource != "" && t.SessionPath == "" {
		c.mu.Lock()
		hasTask := c.tasks[id] != ""
		c.mu.Unlock()
		if hasTask {
			if _, err := c.preparePendingTab(ctx, t); err != nil {
				return err
			}
			return c.launchWithContext(ctx, id, true)
		}
		if err := c.startTabChild(ctx, t, t.DraftSource, true, internal); err != nil {
			return err
		}
		if t.CheckpointTab != "" {
			// The editor can open while its parent is finishing a turn. First
			// submission can also resolve the checkpoint under the same lock.
			c.startWorker(func() { _ = c.pinParentCheckpoint(c.ctx, &t) })
		}
		return nil
	}
	if t.Worktree == "" || t.SessionPath == "" {
		return errors.New("tab workspace or session is missing")
	}
	if _, err = os.Stat(t.Worktree); err != nil {
		return err
	}
	if _, err = os.Stat(t.SessionPath); err != nil {
		return err
	}
	if t.Snapshot != "" {
		wm, e := workspace.New(c.root)
		if e != nil {
			return e
		}
		if e = wm.Verify(ctx, tabSnapshot(t)); e != nil {
			return e
		}
	}
	// Validate the target here. The child opens it for writing and owns any
	// migration, so a locked transcript cannot keep the workspace owner alive.
	source, err := pisession.OpenReadOnly(t.SessionPath)
	if err != nil {
		return err
	}
	if canonicalProjectPath(source.CWD()) != canonicalProjectPath(t.Worktree) {
		return errors.New("tab session workspace does not match its worktree")
	}
	if t.Leaf != "" {
		if err = source.Branch(t.Leaf); err != nil {
			return fmt.Errorf("tab session checkpoint is missing: %w", err)
		}
	}
	return c.startTabChild(ctx, t, t.Worktree, false, internal)
}

func (c *tabController) startTabChild(ctx context.Context, t tabstate.Tab, dir string, draft, internal bool) error {
	id := t.ID
	args := tabRecoveryModelArgs(c.args, t.Settings.Model, internal && !draft)
	harness := t.Settings.Harness
	if !store.ValidHarness(harness) {
		harness = tabStartupHarness(c.args)
	}
	// CLI options override shared runtime preferences, including changes made
	// by other tabs after this tab was created.
	args = append(args, "--harness", harness, "--theme", theme.Current().Name)
	if draft {
		if t.Settings.Model != "" && (internal || !tabArgsHasModel(c.args)) {
			args = append(args, "--model", t.Settings.Model)
		}
	} else {
		args = append(args, "--session", t.SessionPath)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	w, h := c.width, c.height
	if w < 1 {
		w = 80
	}
	if h < 1 {
		h = 23
	}
	task := c.takeTask(id)
	began := time.Now()
	c.startupLog.Event("host.child.pty.begin")
	child, err := tabs.Start(c.ctx, c.exe, args, dir, []string{
		"HOSHI_TAB_CHILD=1", "HOSHI_TAB_ENDPOINT=" + c.addr, "HOSHI_TAB_TOKEN=" + c.token,
		"HOSHI_TAB_ID=" + id, "HOSHI_TAB_LEAF=" + t.Leaf, "HOSHI_TAB_TASK=" + task,
		fmt.Sprintf("HOSHI_TAB_DRAFT=%t", draft), startupLogRunEnv + "=" + c.startupLog.RunName(),
	}, w, h)
	c.startupLog.Result("host.child.pty.end", began, err)
	if err != nil {
		if task != "" {
			c.tasks[id] = task
		}
		return err
	}
	child.EncodeEscape = true
	c.startupLog.Number("host.child.spawned", "pid", child.Cmd.Process.Pid)
	c.sessions[id] = child
	return nil
}
func (c *tabController) retry(id string) {
	c.initialize(id, func(ctx context.Context) error {
		t, err := c.lookup(id)
		if err != nil {
			return err
		}
		if t.DraftSource != "" && t.SessionPath == "" {
			return c.launchWithContext(ctx, id, true)
		}
		if t.Worktree == "" {
			return errors.New("workspace initialization failed; create another tab")
		}
		if t.SessionPath == "" {
			if _, err := c.preparePendingTab(ctx, t); err != nil {
				return err
			}
		}
		return c.launchWithContext(ctx, id, true)
	})
}
func tabSnapshot(t tabstate.Tab) workspace.Snapshot {
	return workspace.Snapshot{ID: t.Snapshot, SourceHead: t.SourceHead, SnapshotCommit: t.SnapshotCommit, Branch: t.Branch, Path: t.Worktree}
}
func (c *tabController) diff(id string) {
	t, err := c.lookup(id)
	if err != nil {
		return
	}
	if t.Snapshot != "" {
		var wm *workspace.Manager
		wm, err = workspace.New(c.root)
		if err == nil {
			var b []byte
			b, err = wm.Diff(c.ctx, tabSnapshot(t))
			if err == nil {
				c.mu.Lock()
				c.messages[id] = string(b)
				if len(b) == 0 {
					c.messages[id] = "No changes since fork"
				}
				c.mu.Unlock()
				return
			}
		}
	}
	c.mu.Lock()
	if err != nil {
		c.messages[id] = err.Error()
	} else {
		c.messages[id] = "No fork baseline"
	}
	c.mu.Unlock()
}

func runWindowTabs(a *app, args []string, in, out *os.File, diag *startupdiag.Log, themeFiles *theme.Watcher) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	state := tabstate.NewWindow(root)
	t := tabstate.Tab{
		Icon: "star", Name: "Main", Worktree: root, Status: tabstate.StatusInitializing,
		Settings: tabstate.Settings{Provider: piProviderForSettings(a.cfg), Model: a.session.Model, Harness: a.harnessMode()},
	}
	began := time.Now()
	err = state.Add(&t)
	diag.Result("host.state.add_main", began, err)
	if err != nil {
		return err
	}
	began = time.Now()
	exe, err := os.Executable()
	if err != nil {
		diag.Result("host.child.executable", began, err)
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	diag.Result("host.child.listener", began, err)
	if err != nil {
		return err
	}
	tokenBytes := make([]byte, 32)
	if _, err = rand.Read(tokenBytes); err != nil {
		listener.Close()
		return err
	}
	token := hex.EncodeToString(tokenBytes)
	c := &tabController{themeFiles: themeFiles, state: state, root: root, args: args, exe: exe, sessions: map[string]*tabs.Session{}, initializing: map[string]context.CancelFunc{}, messages: map[string]string{}, active: t.ID, width: 80, height: 23, ctx: ctx, addr: listener.Addr().String(), token: token, events: make(chan tabEvent, 128), sourceApp: a, relativeNumber: a.cfg.RelativeNumber, startupLog: diag}
	server := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/theme" && r.Method == "GET" && r.Header.Get("Authorization") == "Bearer "+token {
			c.writeTabTheme(w)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/event" || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var ev tabEvent
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&ev) != nil || ev.ID == "" {
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		if _, e := c.lookup(ev.ID); e != nil {
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		if ev.Action == "theme" {
			if !c.setTabTheme(ev.Status) {
				http.Error(w, "invalid", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if ev.Action == "relative-number" {
			if ev.Status != "on" && ev.Status != "off" {
				http.Error(w, "invalid", http.StatusBadRequest)
				return
			}
			if !c.setTabRelativeNumber(ev.Status == "on") {
				http.Error(w, "invalid", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if ev.Action == "status" {
			c.event(ev)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if ev.Action == "materialize-draft" {
			c.serveDraftWorkspace(w, r, ev)
			return
		}
		select {
		case c.events <- ev:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "busy", http.StatusServiceUnavailable)
		}
	})}
	go server.Serve(listener)
	defer server.Close()
	c.launchStartup(t)
	defer func() {
		began := time.Now()
		diag.Event("host.cleanup.begin")
		c.mu.Lock()
		c.closing = true
		c.mu.Unlock()
		cancel()
		c.workers.Wait()
		c.mu.Lock()
		ss := make([]*tabs.Session, 0, len(c.sessions))
		for _, s := range c.sessions {
			ss = append(ss, s)
		}
		c.mu.Unlock()
		for _, s := range ss {
			_ = s.Close()
			diag.ProcessExit("host.child.exit", s.Cmd.Process.Pid, s.ExitError())
		}
		diag.Result("host.cleanup.end", began, nil)
	}()
	return tabs.Run(ctx, in, out, c)
}
