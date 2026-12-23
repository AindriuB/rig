package task

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/git"
)

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestMainCheckoutBusyMidRebaseLinkedWorktree(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	sh(t, filepath.Dir(repo), "init", "-q", "-b", "main", repo)
	sh(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	wt := filepath.Join(t.TempDir(), "wt")
	sh(t, repo, "worktree", "add", "-q", "-b", "task/w", wt)
	r := git.Repo{Dir: wt}

	if why, err := MainCheckoutBusy(context.Background(), r); err != nil || why != "" {
		t.Fatalf("clean worktree: %q, %v", why, err)
	}
	gd, err := r.AbsGitDir(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(gd, "rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	why, err := MainCheckoutBusy(context.Background(), r)
	if err != nil || !strings.Contains(why, "a rebase in progress") {
		t.Fatalf("mid-rebase: %q, %v", why, err)
	}
	if why, _ := MainCheckoutBusy(context.Background(), git.Repo{Dir: repo}); why != "" {
		t.Fatalf("main checkout reported busy: %q", why)
	}
}

// DeleteMerged keeps a branch that moved, one whose commit the base lacks and
// one a worktree has checked out.
func TestDeleteMergedKeepsWhatIsNotSafeToDelete(t *testing.T) {
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "repo")
	sh(t, filepath.Dir(repo), "init", "-q", "-b", "main", repo)
	sh(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	first := sh(t, repo, "rev-parse", "HEAD")
	sh(t, repo, "commit", "-q", "--allow-empty", "-m", "second")
	second := sh(t, repo, "rev-parse", "HEAD")
	sh(t, repo, "branch", "old", first)
	sh(t, repo, "branch", "behind", first)
	wt := filepath.Join(t.TempDir(), "wt")
	sh(t, repo, "worktree", "add", "-q", "-b", "used", wt)
	r := git.Repo{Dir: repo}

	if err := DeleteMerged(ctx, r, "behind", "main", second); !errors.Is(err, git.ErrRefMoved) {
		t.Errorf("moved: %v", err)
	}
	if err := DeleteMerged(ctx, r, "used", "main", second); err == nil || !strings.Contains(err.Error(), "checked out") {
		t.Errorf("checked out: %v", err)
	}
	sh(t, repo, "branch", "base", first)
	sh(t, repo, "branch", "ahead", second)
	if err := DeleteMerged(ctx, r, "ahead", "base", second); err == nil || !strings.Contains(err.Error(), "not in base") {
		t.Errorf("not merged: %v", err)
	}
	if got := sh(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads"); got != "ahead\nbase\nbehind\nmain\nold\nused" {
		t.Fatalf("branches = %q", got)
	}
	if err := DeleteMerged(ctx, r, "old", "main", first); err != nil {
		t.Fatalf("merged: %v", err)
	}
	if ok, err := r.BranchExists(ctx, "old"); err != nil || ok {
		t.Fatalf("old still there: %v, %v", ok, err)
	}
}

// A bare layout's main worktree is the one on the default branch, if its folder
// is still there. A detached one never counts: finish would switch it to the
// default branch.
func TestMainWorktreeInABareLayout(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	bare, wt := filepath.Join(root, "bare.git"), filepath.Join(root, "wt")
	sh(t, root, "init", "-q", "--bare", "-b", "main", bare)
	sh(t, bare, "worktree", "add", "-q", "--orphan", "-b", "main", wt)
	sh(t, wt, "commit", "-q", "--allow-empty", "-m", "first")
	sh(t, bare, "worktree", "add", "-q", "--detach", filepath.Join(root, "detached"), "main")
	find := func() (string, string) {
		t.Helper()
		from := git.Repo{Dir: bare}
		wts, err := from.Worktrees(ctx)
		if err != nil {
			t.Fatal(err)
		}
		dir, branch, err := MainWorktree(ctx, from, wts)
		if err != nil {
			t.Fatal(err)
		}
		return dir, branch
	}

	dir, _ := find()
	got, err := os.Stat(dir)
	want, werr := os.Stat(wt)
	if err != nil || werr != nil || !os.SameFile(got, want) {
		t.Fatalf("dir = %q, want %q", dir, wt)
	}
	if err := os.Rename(wt, wt+"-gone"); err != nil {
		t.Fatal(err)
	}
	if dir, branch := find(); dir != "" || branch != "main" {
		t.Fatalf("folder gone: %q, %q", dir, branch)
	}
}
