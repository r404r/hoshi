package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/iamcheyan/hoshi/internal/testutil"
)

func command(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	b, e := c.CombinedOutput()
	if e != nil {
		t.Fatalf("git %v: %v (%s)", args, e, b)
	}
	return strings.TrimSpace(string(b))
}
func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	command(t, root, "init", "-q")
	command(t, root, "config", "user.name", "Fixture")
	command(t, root, "config", "user.email", "fixture")

	os.WriteFile(filepath.Join(root, "base"), []byte("base\n"), 0644)
	command(t, root, "add", "base")
	command(t, root, "commit", "-qm", "base")
	return root
}

func forkFixture(t *testing.T) (*Manager, Snapshot) {
	t.Helper()
	m, err := New(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m, s
}

// Run a copy of this test executable as git so the same race is exercised
// on platforms with and without executable shell scripts.
func TestMain(m *testing.M) {
	if real := os.Getenv("HOSHI_TEST_REAL_GIT"); real != "" && len(os.Args) >= 4 && os.Args[1] == "-C" {
		if err := interceptedGit(real, os.Args[2], os.Args[3:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func interceptedGit(real, root string, args []string) error {
	git := func(args ...string) *exec.Cmd {
		cmd := exec.Command(real, append([]string{"-C", root}, args...)...)
		cmd.Stderr = os.Stderr
		return cmd
	}
	event := os.Getenv("HOSHI_TEST_GIT_EVENT")
	if event == "fail-add" && len(args) >= 2 && args[0] == "worktree" && args[1] == "add" {
		ref, err := git("for-each-ref", "--format=%(refname)", "refs/heads/hoshi").Output()
		if err != nil {
			return err
		}
		if err := git("update-ref", strings.TrimSpace(string(ref)), "HEAD").Run(); err != nil {
			return err
		}
		return errors.New("simulated worktree add failure")
	}
	cmd := git(args...)
	cmd.Stdout, cmd.Stdin = os.Stdout, os.Stdin
	if err := cmd.Run(); err != nil {
		return err
	}
	if event == "edit" && args[0] == "write-tree" {
		return os.WriteFile(filepath.Join(root, "base"), []byte("edit\n"), 0644)
	}
	if event == "move" && len(args) >= 2 && args[0] == "worktree" && args[1] == "remove" {
		return git("update-ref", os.Getenv("FORK_REF"), os.Getenv("NEW_HEAD"), os.Getenv("SNAPSHOT_HEAD")).Run()
	}
	return nil
}

func interceptGit(t *testing.T, event string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := "git"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSHI_TEST_REAL_GIT", real)
	t.Setenv("HOSHI_TEST_GIT_EVENT", event)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCreateRejectsChangingSource(t *testing.T) {
	root := fixture(t)
	m, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	interceptGit(t, "edit")
	if _, err := m.Create(context.Background()); err == nil || !strings.Contains(err.Error(), "source worktree changed") {
		t.Fatalf("expected source change detection, got %v", err)
	}
	if refs := command(t, root, "for-each-ref", "refs/heads/hoshi"); refs != "" {
		t.Fatalf("unexpected fork refs: %s", refs)
	}
}

func TestRemoveRefusesCommittedChanges(t *testing.T) {
	m, s := forkFixture(t)
	// An empty commit keeps status clean while advancing the branch.
	head := command(t, s.Path, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "fork commit")
	command(t, s.Path, "update-ref", "HEAD", head, s.SnapshotCommit)
	if err := m.Remove(context.Background(), s, false); !errors.Is(err, ErrDirtyWorktree) {
		t.Fatalf("Remove(false) = %v, want ErrDirtyWorktree", err)
	}
	if err := m.Remove(context.Background(), s, true); err == nil {
		t.Fatal("force removed committed changes")
	}
	if got := command(t, s.Path, "rev-parse", "HEAD"); got != head {
		t.Fatalf("fork HEAD = %s, want %s", got, head)
	}
}

func TestRemoveRefusesIgnoredFiles(t *testing.T) {
	m, s := forkFixture(t)
	excludes := filepath.Join(t.TempDir(), "exclude")
	command(t, s.Path, "config", "core.excludesFile", excludes)
	if err := os.WriteFile(excludes, []byte("ignored.txt\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Path, "ignored.txt"), []byte("preserve\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(context.Background(), s, false); !errors.Is(err, ErrDirtyWorktree) {
		t.Fatalf("Remove(false) = %v, want ErrDirtyWorktree", err)
	}
	if err := os.Remove(filepath.Join(s.Path, "ignored.txt")); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(context.Background(), s, false); err != nil {
		t.Fatal(err)
	}
}

func TestFailedAddDoesNotPublishSnapshot(t *testing.T) {
	root := fixture(t)
	m, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	command(t, root, "config", "filter.fail.clean", "cat")
	command(t, root, "config", "filter.fail.smudge", "false")
	command(t, root, "config", "filter.fail.required", "true")
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("base filter=fail\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(context.Background()); err == nil {
		t.Fatal("Create succeeded despite failed checkout")
	}
	if refs := command(t, root, "for-each-ref", "refs/heads/hoshi"); refs != "" {
		t.Fatalf("unexpected fork refs: %s", refs)
	}
}

func TestFailedAddPreservesMovedBranch(t *testing.T) {
	root := fixture(t)
	m, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	want := command(t, root, "rev-parse", "HEAD")
	interceptGit(t, "fail-add")
	if _, err := m.Create(context.Background()); err == nil {
		t.Fatal("Create succeeded despite failed add")
	}
	if got := command(t, root, "for-each-ref", "--format=%(objectname)", "refs/heads/hoshi"); got != want {
		t.Fatalf("rollback lost moved branch: got %q, want %s", got, want)
	}
}

func TestBranchMovedDuringRemovalIsNotDeleted(t *testing.T) {
	m, s := forkFixture(t)
	t.Setenv("NEW_HEAD", s.SourceHead)
	t.Setenv("FORK_REF", "refs/heads/"+s.Branch)
	t.Setenv("SNAPSHOT_HEAD", s.SnapshotCommit)
	interceptGit(t, "move")
	if err := m.Remove(context.Background(), s, true); err == nil {
		t.Fatal("Remove deleted a branch that moved during removal")
	}
	if got := command(t, m.Root(), "rev-parse", "refs/heads/"+s.Branch); got != s.SourceHead {
		t.Fatalf("branch moved to %s, got %s", s.SourceHead, got)
	}
}

func TestSnapshotInheritanceAndParentIsolation(t *testing.T) {
	root := fixture(t)
	os.WriteFile(filepath.Join(root, "base"), []byte("unstaged\n"), 0644)
	if err := os.Chmod(filepath.Join(root, "base"), 0755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "staged-delete"), []byte("delete me\n"), 0644)
	command(t, root, "add", "staged-delete")
	command(t, root, "commit", "-qm", "extra")
	os.Remove(filepath.Join(root, "staged-delete"))
	command(t, root, "add", "-u")
	os.WriteFile(filepath.Join(root, "new-file"), []byte("untracked\n"), 0644)
	os.WriteFile(filepath.Join(root, "ignored"), []byte("secret\n"), 0644)
	os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored\n"), 0644)
	command(t, root, "add", ".gitignore")
	command(t, root, "commit", "-qm", "ignore rule")
	idx := command(t, root, "rev-parse", "--git-path", "index")
	if !filepath.IsAbs(idx) {
		idx = filepath.Join(root, idx)
	}
	before, e := os.ReadFile(idx)
	if e != nil {
		t.Fatal(e)
	}
	m, e := New(root)
	if e != nil {
		t.Fatal(e)
	}
	s, e := m.Create(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	after, e := os.ReadFile(idx)
	if e != nil {
		t.Fatal(e)
	}
	if string(before) != string(after) {
		t.Fatal("parent index changed")
	}
	if got := command(t, root, "status", "--porcelain"); got == "" {
		t.Fatal("parent dirty state was cleared")
	}
	if _, e = os.Stat(filepath.Join(s.Path, "new-file")); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(s.Path, "staged-delete")); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("staged deletion was not inherited: %v", e)
	}
	if _, e = os.Stat(filepath.Join(s.Path, "ignored")); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("ignored file inherited: %v", e)
	}
	info, e := os.Stat(filepath.Join(s.Path, "base"))
	if e != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
		t.Fatalf("executable bit lost: %v", e)
	}
	if e = m.Verify(context.Background(), s); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(s.Path, "base"), []byte("fork edit\n"), 0755)
	diff, e := m.Diff(context.Background(), s)
	if e != nil || !strings.Contains(string(diff), "fork edit") {
		t.Fatalf("diff %q, %v", diff, e)
	}
	os.WriteFile(filepath.Join(s.Path, "added.txt"), []byte("untracked addition\n"), 0644)
	diff, e = m.Diff(context.Background(), s)
	if e != nil || !strings.Contains(string(diff), "untracked addition") {
		t.Fatalf("untracked diff %q, %v", diff, e)
	}
	if e = m.Remove(context.Background(), s, false); !errors.Is(e, ErrDirtyWorktree) {
		t.Fatalf("dirty removal: %v", e)
	}
	if e = m.Remove(context.Background(), s, true); e != nil {
		t.Fatal(e)
	}
}
func TestDiffGitPatch(t *testing.T) {
	m, s := forkFixture(t)
	ctx := context.Background()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("outside contents"), 0600); err != nil {
		t.Fatal(err)
	}
	wantParts := []string{"GIT binary patch", "+unstaged"}
	if runtime.GOOS != "windows" {
		wantParts = append(wantParts, "new file mode 100755")
	}
	t.Run("symlink fixtures", func(t *testing.T) {
		for name, dest := range map[string]string{"link": target, "dangling": "missing"} {
			testutil.CheckSymlink(t, os.Symlink(dest, filepath.Join(s.Path, name)))
		}
		wantParts = append(wantParts, "new file mode 120000", "+"+filepath.ToSlash(target), "+missing")
	})
	if err := os.WriteFile(filepath.Join(s.Path, "binary"), []byte("a\x00b"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Path, "base"), []byte("staged"), 0644); err != nil {
		t.Fatal(err)
	}
	command(t, s.Path, "add", "base")
	if err := os.WriteFile(filepath.Join(s.Path, "base"), []byte("unstaged"), 0644); err != nil {
		t.Fatal(err)
	}
	before := command(t, s.Path, "write-tree")
	patch, err := m.Diff(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range wantParts {
		if !strings.Contains(string(patch), want) {
			t.Errorf("patch missing %q", want)
		}
	}
	if strings.Contains(string(patch), "outside contents") || command(t, s.Path, "write-tree") != before {
		t.Fatal("read link target or changed fork index")
	}
	file := filepath.Join(t.TempDir(), "changes.patch")
	if err := os.WriteFile(file, patch, 0600); err != nil {
		t.Fatal(err)
	}
	command(t, m.Root(), "apply", "--check", file)
}

func TestDiffSkipsFIFO(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX FIFO")
	}
	if _, err := exec.LookPath("mkfifo"); err != nil {
		t.Skip("mkfifo unavailable")
	}
	m, s := forkFixture(t)
	if err := exec.Command("mkfifo", filepath.Join(s.Path, "pipe")).Run(); err != nil {
		t.Fatal(err)
	}
	if patch, err := m.Diff(context.Background(), s); err != nil || len(patch) != 0 {
		t.Fatalf("FIFO diff: %d bytes, %v", len(patch), err)
	}
}

func TestDiffLimit(t *testing.T) {
	for _, name := range []string{"base", "untracked"} {
		t.Run(name, func(t *testing.T) {
			m, s := forkFixture(t)
			if err := os.WriteFile(filepath.Join(s.Path, name), []byte(strings.Repeat("x", maxDiffBytes)), 0644); err != nil {
				t.Fatal(err)
			}
			if out, err := m.Diff(context.Background(), s); err == nil || !strings.Contains(err.Error(), "exceeds limit") || out != nil {
				t.Fatalf("oversized diff: %d bytes, %v", len(out), err)
			}
		})
	}
}

func TestNestedForkOutlivesSource(t *testing.T) {
	m, parent := forkFixture(t)
	ctx := context.Background()
	source, err := New(parent.Path)
	if err != nil {
		t.Fatal(err)
	}
	child, err := source.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(child.Path) != len(parent.Path) {
		t.Fatalf("nested path grew: %s", child.Path)
	}
	if err := m.Remove(ctx, parent, false); err != nil {
		t.Fatal(err)
	}
	original, err := New(m.Root())
	if err != nil {
		t.Fatal(err)
	}
	if err := original.Verify(ctx, child); err != nil {
		t.Fatal(err)
	}
	if patch, err := original.Diff(ctx, child); err != nil || len(patch) != 0 {
		t.Fatalf("child diff: %d bytes, %v", len(patch), err)
	}
	if err := original.Remove(ctx, child, false); err != nil {
		t.Fatal(err)
	}
}

func TestMissingWorkspaceAndCancellation(t *testing.T) {
	if _, e := New(t.TempDir()); !errors.Is(e, ErrNotGitWorkspace) {
		t.Fatalf("non-Git: %v", e)
	}
	root := fixture(t)
	m, e := New(root)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = m.Create(ctx); !errors.Is(e, context.Canceled) {
		t.Fatalf("cancel: %v", e)
	}
}
func TestConcurrentCreatesUnique(t *testing.T) {
	root := fixture(t)
	m, e := New(root)
	if e != nil {
		t.Fatal(e)
	}
	const n = 4
	got := make(chan Snapshot, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			s, e := m.Create(context.Background())
			if e != nil {
				errs <- e
				return
			}
			got <- s
		}()
	}
	seen := map[string]bool{}
	for i := 0; i < n; i++ {
		select {
		case e := <-errs:
			t.Fatal(e)
		case s := <-got:
			if seen[s.ID] {
				t.Fatal("duplicate ID")
			}
			seen[s.ID] = true
		}
	}
}

func TestSnapshotExcludesHoshiTabstate(t *testing.T) {
	root := fixture(t)
	stateDir := filepath.Join(root, ".hoshi", "tabstate")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "state.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "state.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Remove(context.Background(), s, true)
	if _, err := os.Stat(filepath.Join(s.Path, ".hoshi", "tabstate", "state.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fork snapshot leaked .hoshi/tabstate: %v", err)
	}
}

func TestGitEnvironmentOmitsTabSettings(t *testing.T) {
	t.Setenv("HOSHI_TAB_TOKEN", "fixture")
	cmd := gitCommand(t.Context(), t.TempDir(), []string{"GIT_AUTHOR_NAME=fixture"}, "status")
	env := strings.Join(cmd.Env, "\n")
	if strings.Contains(env, "HOSHI_TAB_TOKEN=") || !strings.Contains(env, "GIT_AUTHOR_NAME=fixture") || !strings.Contains(env, "GIT_OPTIONAL_LOCKS=0") {
		t.Error("wrong git child environment")
	}
}
