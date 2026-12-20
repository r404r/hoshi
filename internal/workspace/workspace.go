package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

const maxDiffBytes = 1 << 20

var ErrNotGitWorkspace = errors.New("workspace is not a Git repository")
var ErrDirtyWorktree = errors.New("worktree has local changes")
var ErrMissingWorktree = errors.New("worktree no longer exists")

// Snapshot records the immutable baseline and Git references for one fork.
type Snapshot struct {
	ID             string `json:"id"`
	SourceHead     string `json:"source_head"`
	SnapshotCommit string `json:"snapshot_commit"`
	Branch         string `json:"branch"`
	Path           string `json:"path"`
}

type Manager struct {
	root   string
	common string
	mu     sync.Mutex
}

func New(root string) (*Manager, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	out, err := git(context.Background(), abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, ErrNotGitWorkspace
	}
	canonical, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, ErrNotGitWorkspace
	}
	common, err := git(context.Background(), canonical, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, ErrNotGitWorkspace
	}
	return &Manager{root: canonical, common: filepath.Clean(strings.TrimSpace(string(common)))}, nil
}

// Keep every generation beside the main checkout, independent of its source.
func (m *Manager) forkPath(id string) string {
	base := m.common
	if filepath.Base(base) == ".git" {
		base = filepath.Dir(base)
	}
	return base + "-fork-" + id
}

func (m *Manager) Root() string { return m.root }

// Create snapshots the parent's tracked index and worktree changes plus nonignored untracked files.
func (m *Manager) Create(ctx context.Context) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	id, err := uniqueID()
	if err != nil {
		return Snapshot{}, err
	}
	branch := "hoshi/fork-" + id
	path := m.forkPath(id)
	headBytes, err := git(ctx, m.root, "rev-parse", "HEAD")
	if err != nil {
		return Snapshot{}, safeGitError(err)
	}
	head := strings.TrimSpace(string(headBytes))
	tree, err := snapshotTree(ctx, m.root, head)
	if err != nil {
		return Snapshot{}, err
	}
	commitBytes, err := git(ctx, m.root, "-c", "user.name=Hoshi Snapshot", "-c", "user.email=hoshi-snapshot@localhost", "commit-tree", tree, "-p", head, "-m", "Hoshi fork snapshot")
	if err != nil {
		return Snapshot{}, safeGitError(err)
	}
	commit := strings.TrimSpace(string(commitBytes))

	// The commit is still unreferenced. Rebuild from HEAD without trusting
	// the first index's cached file metadata before publishing the fork.
	treeAgain, err := snapshotTree(ctx, m.root, head)
	if err != nil {
		return Snapshot{}, err
	}
	if treeAgain != tree {
		return Snapshot{}, errors.New("source worktree changed while snapshotting")
	}
	headAgain, err := git(ctx, m.root, "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(string(headAgain)) != head {
		return Snapshot{}, errors.New("source HEAD changed while snapshotting")
	}
	s := Snapshot{ID: id, SourceHead: head, SnapshotCommit: commit, Branch: branch, Path: path}
	// Reserve the ref only if absent, so rollback never owns a pre-existing branch.
	if _, err := git(ctx, m.root, "update-ref", "--no-deref", "refs/heads/"+branch, commit, ""); err != nil {
		return Snapshot{}, safeGitError(err)
	}
	if _, err := git(ctx, m.root, "worktree", "add", path, branch); err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// A failed post-checkout hook can leave a complete worktree behind.
		// Never force removal of a dirty or unverified checkout.
		if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
			_ = m.deleteBranch(cleanup, s)
		} else if statErr == nil {
			_ = m.Remove(cleanup, s, false)
		}
		return Snapshot{}, safeGitError(err)
	}
	return s, nil
}

func snapshotTree(ctx context.Context, root, head string) (string, error) {
	dir, err := os.MkdirTemp("", "hoshi-workspace-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	if _, err := gitEnv(ctx, root, env, "read-tree", head); err != nil {
		return "", safeGitError(err)
	}
	if _, err := gitEnv(ctx, root, env, "add", "-A", "--", ".", ":(exclude).hoshi/tabstate"); err != nil {
		return "", safeGitError(err)
	}
	tree, err := gitEnv(ctx, root, env, "write-tree")
	if err != nil {
		return "", safeGitError(err)
	}
	return strings.TrimSpace(string(tree)), nil
}

// Diff returns the fork's changes relative to the recorded snapshot commit.
func (m *Manager) Diff(ctx context.Context, s Snapshot) ([]byte, error) {
	if err := m.Verify(ctx, s); err != nil {
		return nil, err
	}
	// Git stages link text, executable modes and binary blobs without reading FIFOs.
	tree, err := snapshotTree(ctx, s.Path, s.SnapshotCommit)
	if err != nil {
		return nil, err
	}
	cmd := gitCommand(ctx, s.Path, nil, "diff", "--no-ext-diff", "--no-textconv", "--binary", s.SnapshotCommit, tree, "--")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, safeGitError(err)
	}
	if err := cmd.Start(); err != nil {
		return nil, safeGitError(err)
	}
	out, err := io.ReadAll(io.LimitReader(stdout, maxDiffBytes+1))
	if err != nil || len(out) > maxDiffBytes {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if len(out) > maxDiffBytes {
		return nil, errors.New("diff output exceeds limit")
	}
	if err != nil || waitErr != nil {
		return nil, safeGitError(errors.Join(err, waitErr))
	}
	return out, nil
}

// Verify reports whether the registered worktree path still exists and is a Git worktree.
func (m *Manager) Verify(ctx context.Context, s Snapshot) error {
	if err := m.validate(s); err != nil {
		return err
	}
	info, err := os.Lstat(s.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrMissingWorktree
		}
		return err
	}
	if !info.IsDir() {
		return ErrMissingWorktree
	}
	common, err := git(ctx, s.Path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || filepath.Clean(strings.TrimSpace(string(common))) != m.common {
		return ErrMissingWorktree
	}
	branch, err := git(ctx, s.Path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || strings.TrimSpace(string(branch)) != s.Branch {
		return ErrMissingWorktree
	}
	out, err := git(ctx, s.Path, "rev-parse", "--show-toplevel")
	if err != nil {
		return ErrMissingWorktree
	}
	if filepath.Clean(strings.TrimSpace(string(out))) != s.Path {
		return ErrMissingWorktree
	}
	return nil
}

// Remove refuses to discard commits even when force allows local changes.
func (m *Manager) Remove(ctx context.Context, s Snapshot, force bool) error {
	if err := m.Verify(ctx, s); err != nil {
		return err
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	} else {
		out, err := git(ctx, s.Path, "status", "--porcelain", "--untracked-files=all", "--ignored")
		if err != nil {
			return safeGitError(err)
		}
		if len(out) != 0 {
			return ErrDirtyWorktree
		}
	}
	head, err := git(ctx, s.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return safeGitError(err)
	}
	if strings.TrimSpace(string(head)) != s.SnapshotCommit {
		return ErrDirtyWorktree
	}
	if _, err := git(ctx, m.root, append(args, s.Path)...); err != nil {
		return safeGitError(err)
	}
	return m.deleteBranch(ctx, s)
}

// Delete only the ref at the verified commit, even if it moved after removal.
func (m *Manager) deleteBranch(ctx context.Context, s Snapshot) error {
	_, err := git(ctx, m.root, "update-ref", "--no-deref", "-d", "refs/heads/"+s.Branch, s.SnapshotCommit)
	return safeGitError(err)
}

func (m *Manager) validate(s Snapshot) error {
	_, idErr := hex.DecodeString(s.ID)
	_, commitErr := hex.DecodeString(s.SnapshotCommit)
	if len(s.ID) != 24 || idErr != nil || s.Branch != "hoshi/fork-"+s.ID ||
		commitErr != nil || (len(s.SnapshotCommit) != 40 && len(s.SnapshotCommit) != 64) {
		return errors.New("invalid snapshot metadata")
	}
	if s.Path != m.forkPath(s.ID) {
		return errors.New("snapshot path is outside the managed workspace")
	}
	return nil
}

func uniqueID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return gitEnv(ctx, dir, nil, args...)
}
func gitCommand(ctx context.Context, dir string, extra []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cleanGitEnvironment(os.Environ()), "GIT_OPTIONAL_LOCKS=0")
	cmd.Env = append(cmd.Env, extra...)
	subprocess.Isolate(cmd)
	return cmd
}

func gitEnv(ctx context.Context, dir string, extra []string, args ...string) ([]byte, error) {
	out, err := gitCommand(ctx, dir, extra, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("git operation failed")
	}
	return out, nil
}
func cleanGitEnvironment(env []string) []string {
	out := make([]string, 0, len(env))
	for _, item := range env {
		key, _, _ := strings.Cut(item, "=")
		if !strings.HasPrefix(key, "GIT_") {
			out = append(out, item)
		}
	}
	return out
}
func safeGitError(err error) error {
	if err == nil {
		return nil
	}
	return errors.New("Git workspace operation failed")
}

// Marshal writes portable snapshot metadata without exposing environment values.
func (s Snapshot) Marshal() ([]byte, error) { return json.Marshal(s) }
