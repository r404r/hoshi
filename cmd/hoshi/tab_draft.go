package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/tabstate"
	"github.com/iamcheyan/hoshi/internal/workspace"
)

// Inline images are resolved from the source checkout during validation. Keep
// their bytes for retry if the user submits the same text after an init error.
type draftInlineImages struct {
	original, rewritten string
	images              []chat.Image
}

type draftWorkspace struct {
	Dir     string `json:"dir"`
	Session string `json:"session"`
}

func (a *app) tabSettings() tabstate.Settings {
	return tabstate.Settings{Model: a.session.Model, Provider: piProviderForSettings(a.cfg), Harness: a.harnessMode()}
}

// The draft editor keeps the submitted parts in memory and continues on the
// same PTY. The host receives only metadata and returns the new workspace.
func (a *app) activateDraftTab() error {
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(interrupt, 5*time.Minute)
	defer cancel()
	res, err := postTabEvent(ctx, tabEvent{Action: "materialize-draft", Settings: a.tabSettings()})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body := io.LimitReader(res.Body, 32<<10)
	if res.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(body)
		if message := strings.TrimSpace(string(detail)); message != "" {
			return errors.New(message)
		}
		return fmt.Errorf("tab host rejected initialization (%s)", res.Status)
	}
	var dest draftWorkspace
	if err = json.NewDecoder(body).Decode(&dest); err != nil {
		return err
	}
	if !filepath.IsAbs(dest.Dir) || !filepath.IsAbs(dest.Session) {
		return errors.New("tab host returned invalid workspace paths")
	}
	session, err := store.OpenPiPath(dest.Session)
	if err != nil {
		return err
	}
	if session.ExternalPi || session.Pi == nil || canonicalProjectPath(session.Pi.CWD()) != canonicalProjectPath(dest.Dir) {
		return errors.New("tab session workspace does not match its worktree")
	}
	err = os.Chdir(dest.Dir)
	if err != nil {
		return err
	}
	a.branchAt = time.Time{}
	session.Name, session.Model = a.session.Name, a.session.Model
	a.history.Enabled = true
	a.history.PiDir = filepath.Dir(dest.Session)
	a.resumeDefault = nil
	a.setActiveSession(session)
	if a.sessionSnapshot {
		return store.ErrSessionOpen
	}
	a.tabDraft = false
	return nil
}

func (c *tabController) serveDraftWorkspace(w http.ResponseWriter, r *http.Request, event tabEvent) {
	dest, err := c.materializeDraft(r.Context(), event)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(dest)
}

func (c *tabController) materializeDraft(request context.Context, event tabEvent) (_ draftWorkspace, err error) {
	id := event.ID
	c.mu.Lock()
	tab, err := c.lookup(id)
	if err != nil {
		c.mu.Unlock()
		return draftWorkspace{}, err
	}
	if c.closing || c.sessions[id] == nil || tab.DraftSource == "" || event.Settings.Model == "" {
		c.mu.Unlock()
		return draftWorkspace{}, errors.New("draft tab is unavailable")
	}
	if c.initializing[id] != nil {
		c.mu.Unlock()
		return draftWorkspace{}, errors.New("tab initialization is still running")
	}
	if tab.SessionPath != "" {
		c.mu.Unlock()
		return draftWorkspace{Dir: tab.Worktree, Session: tab.SessionPath}, nil
	}
	// Use the same initialization slot and shutdown accounting as launches and
	// explicit forks. Retrying a canceled request cannot start a second snapshot.
	if !store.ValidHarness(event.Settings.Harness) {
		event.Settings.Harness = tab.Settings.Harness
	}
	tab.Settings = event.Settings
	if err := c.state.Update(id, func(t *tabstate.Tab) error {
		t.Settings = tab.Settings
		t.Status, t.LastError = tabstate.StatusInitializing, ""
		return nil
	}); err != nil {
		c.mu.Unlock()
		return draftWorkspace{}, err
	}
	ctx, cancel := context.WithCancel(c.ctx)
	c.initializing[id] = cancel
	delete(c.messages, id)
	c.workers.Add(1)
	c.mu.Unlock()
	stop := context.AfterFunc(request, cancel)
	defer func() {
		defer c.workers.Done()
		defer cancel()
		stop()
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.initializing, id)
		if err != nil {
			status := tabstate.StatusFailed
			if ctx.Err() != nil {
				status = tabstate.StatusInterrupted
			}
			_ = c.state.Update(id, func(t *tabstate.Tab) error {
				t.Status, t.LastError = status, err.Error()
				return nil
			})
		}
	}()
	return c.preparePendingTab(ctx, tab)
}

// pinParentCheckpoint only reads session metadata. An active turn reports its
// final leaf before unlocking, and explicit historical selections stay pinned.
func (c *tabController) pinParentCheckpoint(ctx context.Context, tab *tabstate.Tab) error {
	unlock, err := tabCheckpointLock(ctx, tab.DraftSource)
	if err != nil {
		return err
	}
	defer unlock()
	return c.refreshParentCheckpoint(tab)
}

// refreshParentCheckpoint is called while holding the source checkout lock.
func (c *tabController) refreshParentCheckpoint(tab *tabstate.Tab) error {
	if tab.CheckpointTab == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	latest, err := c.lookup(tab.ID)
	if err != nil {
		return err
	}
	tab.ParentSession, tab.ParentLeaf = latest.ParentSession, latest.ParentLeaf
	if latest.CheckpointTab == "" {
		return nil
	}
	parent, err := c.lookup(latest.CheckpointTab)
	if err != nil {
		return err
	}
	if parent.SessionPath != "" {
		tab.ParentSession, tab.ParentLeaf = parent.SessionPath, parent.Leaf
	}
	return c.state.Update(tab.ID, func(t *tabstate.Tab) error {
		t.ParentSession, t.ParentLeaf = tab.ParentSession, tab.ParentLeaf
		t.CheckpointTab = ""
		return nil
	})
}

func (c *tabController) preparePendingTab(ctx context.Context, tab tabstate.Tab) (draftWorkspace, error) {
	if tab.Worktree == "" {
		if err := c.snapshotTab(ctx, &tab); err != nil {
			return draftWorkspace{}, err
		}
	} else if tab.Snapshot != "" {
		wm, err := workspace.New(tab.Worktree)
		if err != nil {
			return draftWorkspace{}, err
		}
		if err = wm.Verify(ctx, tabSnapshot(tab)); err != nil {
			return draftWorkspace{}, err
		}
	}

	source := store.Session{Model: tab.Settings.Model}
	preparer := &app{}
	if tab.Fork && tab.ParentSession != "" {
		manager, err := pisession.OpenReadOnly(tab.ParentSession)
		if err != nil {
			return draftWorkspace{}, err
		}
		if tab.ParentLeaf == "" {
			manager.ResetLeaf()
		} else if err = manager.Branch(tab.ParentLeaf); err != nil {
			return draftWorkspace{}, fmt.Errorf("fork parent checkpoint: %w", err)
		}
		source = store.PiSessionView(manager)
		if source.Model == "" {
			source.Model = tab.Settings.Model
		}
		// Use the checkpoint's backend for the handoff and the draft's
		// selected provider and model for the new session.
		preparer, err = tabApp(c.sourceApp, tabstate.Tab{}, source)
		if err != nil {
			return draftWorkspace{}, err
		}
	}
	path, err := preparer.prepareTabSessionWithSettings(ctx, source, tab.Worktree, tab.SnapshotCommit, c.sessionDir(tab.Worktree), tab.Fork, tab.Settings)
	if err != nil {
		return draftWorkspace{}, err
	}
	if err = c.state.Update(tab.ID, func(t *tabstate.Tab) error {
		t.SessionPath, t.Status = path, tabstate.StatusIdle
		return nil
	}); err != nil {
		// A failed directory sync can follow a successful metadata rename.
		if saved, lookupErr := c.lookup(tab.ID); lookupErr == nil && saved.SessionPath != path {
			_ = os.Remove(path)
		}
		return draftWorkspace{}, err
	}
	return draftWorkspace{Dir: tab.Worktree, Session: path}, nil
}

func (c *tabController) snapshotTab(ctx context.Context, tab *tabstate.Tab) error {
	unlock, err := tabCheckpointLock(ctx, tab.DraftSource)
	if err != nil {
		return err
	}
	defer unlock()
	if err = c.refreshParentCheckpoint(tab); err != nil {
		return err
	}
	wm, err := workspace.New(tab.DraftSource)
	if err != nil {
		return err
	}
	snap, err := wm.Create(ctx)
	if err != nil {
		return err
	}
	if err = c.state.Update(tab.ID, func(t *tabstate.Tab) error {
		t.Worktree = snap.Path
		t.Branch = snap.Branch
		t.Snapshot = snap.ID
		t.SnapshotCommit = snap.SnapshotCommit
		t.SourceHead = snap.SourceHead
		return nil
	}); err != nil {
		if saved, lookupErr := c.lookup(tab.ID); lookupErr == nil && saved.Snapshot != snap.ID {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if cleanupErr := wm.Remove(cleanup, snap, false); cleanupErr != nil {
				err = fmt.Errorf("%w; worktree cleanup failed at %s: %v", err, snap.Path, cleanupErr)
			}
		}
		return err
	}
	tab.Worktree, tab.SnapshotCommit = snap.Path, snap.SnapshotCommit
	return nil
}
