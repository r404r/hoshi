// Package tabstate tracks tabs and their session and worktree relations in memory.
package tabstate

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Status describes runtime activity independently of tab visibility.
type Status string

const (
	StatusInitializing Status = "initializing"
	StatusRunning      Status = "running"
	StatusInterrupted  Status = "interrupted"
	StatusWaiting      Status = "waiting"
	StatusIdle         Status = "idle"
	StatusFailed       Status = "failed"
	StatusCompleted    Status = "completed"
)

func (status Status) valid() bool {
	switch status {
	case StatusInitializing, StatusRunning, StatusInterrupted, StatusWaiting, StatusIdle, StatusFailed, StatusCompleted:
		return true
	}
	return false
}

// Settings contains non-secret per-tab model and execution preferences.
type Settings struct {
	Model         string
	Provider      string
	ThinkingLevel string
	Harness       string
}

// Tab relates a session to a worktree. Empty paths are valid during initialization.
// ID and CreatedAt are immutable after Add.
type Tab struct {
	ID             string
	Name           string
	Icon           string
	SessionPath    string
	ParentSession  string
	ParentTab      string
	DraftSource    string // Source checkout for a pending tab.
	Worktree       string
	Branch         string
	Snapshot       string
	SnapshotCommit string
	Leaf           string
	ParentLeaf     string
	Fork           bool
	SourceHead     string
	Open           bool
	Status         Status
	CreatedAt      time.Time
	UpdatedAt      time.Time
	LastError      string
	HandoffPath    string
	Settings       Settings
	// CheckpointTab identifies the live tab whose finishing turn will pin the checkpoint.
	CheckpointTab string
}

// State is a detached snapshot of a window.
type State struct {
	Workspace string
	ActiveTab string
	Tabs      []Tab
}

var (
	ErrNotFound     = errors.New("tab not found")
	ErrInvalidState = errors.New("invalid tab state")
)

// Store holds one window's tabs and is safe for concurrent use.
type Store struct {
	mu     sync.Mutex
	window State
}

// NewWindow creates an independent, empty tab layout for root.
func NewWindow(root string) *Store {
	return &Store{window: State{Workspace: root}}
}

// Load marks initializing and running tabs interrupted when restarting the
// owning runtime. Use List to poll without interrupting live work.
func (s *Store) Load() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.window.Tabs {
		tab := &s.window.Tabs[i]
		if tab.Status == StatusInitializing || tab.Status == StatusRunning {
			tab.Status = StatusInterrupted
			tab.UpdatedAt = time.Now().UTC()
		}
	}
	state := s.window
	state.Tabs = slices.Clone(state.Tabs)
	return state, nil
}

// Add assigns a stable ID and timestamps, opens the tab and selects it.
// Empty status defaults to initializing. The caller's value changes only on success.
func (s *Store) Add(tab *Tab) error {
	if tab == nil {
		return errors.New("nil tab")
	}
	candidate := *tab
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	candidate.ID = hex.EncodeToString(id[:])
	if candidate.Icon == "" {
		candidate.Icon = RandomIcon(id[0])
	}
	candidate.CreatedAt = time.Now().UTC()
	candidate.UpdatedAt = candidate.CreatedAt
	candidate.Open = true
	if candidate.Status == "" {
		candidate.Status = StatusInitializing
	}
	if !candidate.Status.valid() {
		return ErrInvalidState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.window.Tabs {
		if existing.ID == candidate.ID {
			return ErrInvalidState
		}
	}
	s.window.Tabs = append(s.window.Tabs, candidate)
	s.window.ActiveTab = candidate.ID
	*tab = candidate
	return nil
}

// Update applies change to a copy under the window lock. Returning an error
// leaves the tab unchanged. The callback must not call Store methods.
func (s *Store) Update(id string, change func(*Tab) error) error {
	if change == nil {
		return errors.New("nil change")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, original := range s.window.Tabs {
		if original.ID != id {
			continue
		}
		tab := original
		if err := change(&tab); err != nil {
			return err
		}
		if tab.ID != original.ID || tab.CreatedAt != original.CreatedAt {
			return errors.New("tab identity is immutable")
		}
		if !tab.Status.valid() {
			return ErrInvalidState
		}
		tab.UpdatedAt = time.Now().UTC()
		s.window.Tabs[i] = tab
		// The snapshot worker may not acquire its checkout lock until another
		// turn has run. Publish this turn's leaf and resolve its waiters together.
		if (original.Status == StatusRunning || original.Status == StatusWaiting) && (tab.Status == StatusIdle || tab.Status == StatusFailed || tab.Status == StatusInterrupted || tab.Status == StatusCompleted) {
			for j := range s.window.Tabs {
				draft := &s.window.Tabs[j]
				if draft.CheckpointTab == id {
					if tab.SessionPath != "" {
						draft.ParentSession, draft.ParentLeaf = tab.SessionPath, tab.Leaf
					}
					draft.CheckpointTab = ""
					draft.UpdatedAt = tab.UpdatedAt
				}
			}
		}
		if !tab.Open && s.window.ActiveTab == id {
			s.window.ActiveTab = ""
		}
		return nil
	}
	return ErrNotFound
}

// Close hides a tab and clears its selection without deleting any resources.
func (s *Store) Close(id string) error {
	return s.Update(id, func(tab *Tab) error { tab.Open = false; return nil })
}

// Reopen reveals an existing tab without changing its activity or selection.
func (s *Store) Reopen(id string) error {
	return s.Update(id, func(tab *Tab) error { tab.Open = true; return nil })
}

// Select activates an open tab. An empty ID clears the selection.
func (s *Store) Select(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		s.window.ActiveTab = ""
		return nil
	}
	for _, tab := range s.window.Tabs {
		if tab.ID == id && tab.Open {
			s.window.ActiveTab = id
			return nil
		}
	}
	return ErrNotFound
}

// List returns tabs in creation order, optionally including closed tabs. It
// leaves live runtime statuses untouched and returns independently owned values.
func (s *Store) List(includeClosed bool) ([]Tab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tabs := make([]Tab, 0, len(s.window.Tabs))
	for _, tab := range s.window.Tabs {
		if includeClosed || tab.Open {
			tabs = append(tabs, tab)
		}
	}
	return tabs, nil
}

// MissingWorktrees returns open and closed tabs whose nonempty worktree path
// is missing or no longer a directory. Other filesystem errors are returned.
// Relative paths are resolved against the workspace. Pending empty paths are skipped.
func (s *Store) MissingWorktrees() ([]Tab, error) {
	tabs, err := s.List(true)
	if err != nil {
		return nil, err
	}
	missing := []Tab{}
	for _, tab := range tabs {
		if tab.Worktree == "" {
			continue
		}
		path := tab.Worktree
		if !filepath.IsAbs(path) {
			path = filepath.Join(s.window.Workspace, path)
		}
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, tab)
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			missing = append(missing, tab)
		}
	}
	return missing, nil
}
