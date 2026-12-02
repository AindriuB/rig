package task

import (
	"context"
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
