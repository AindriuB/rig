package task

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/AindriuB/rig/internal/git"
)

// MergeBase is the branch finish merges into: origin's HEAD branch, else main,
// master, trunk or develop, else the current branch. It is "" when the checkout
// is on no branch and there is no default one.
func MergeBase(ctx context.Context, repo git.Repo) (string, error) {
	b, err := repo.DefaultBranch(ctx)
	if err != nil || b != "" {
		return b, err
	}
	return repo.HeadBranch(ctx)
}

// BaseBranch is the branch a task starts from: MergeBase, else HEAD.
func BaseBranch(ctx context.Context, repo git.Repo) (string, error) {
	b, err := MergeBase(ctx, repo)
	if err == nil && b == "" {
		b = "HEAD"
	}
	return b, err
}

// MainWorktree is the checkout that task start and finish work from, among wts
// as from lists them: the first one or, in a bare layout, the linked worktree
// that has the default branch checked out. dir is "" when a bare layout has
// none; branch is then the one that needs a worktree, or "" when the bare
// repository has no default branch either.
func MainWorktree(ctx context.Context, from git.Repo, wts []git.Worktree) (dir, branch string, err error) {
	if len(wts) == 0 {
		return "", "", nil
	}
	if !wts[0].Bare {
		return filepath.FromSlash(wts[0].Path), "", nil
	}
	// Not wts[0].Path: for a bare proj/.git git lists proj.
	common, err := from.CommonDir(ctx)
	if err != nil {
		return "", "", err
	}
	bare := git.Repo{GitDir: common}
	branch, err = bare.DefaultBranch(ctx)
	if err == nil && branch == "" {
		branch, err = bare.HeadBranch(ctx)
	}
	if err != nil || branch == "" {
		return "", "", err
	}
	for _, w := range wts[1:] {
		p := filepath.FromSlash(w.Path)
		if w.Branch == branch && isCheckoutOf(ctx, p, common, branch) {
			return p, branch, nil
		}
	}
	return "", branch, nil
}

// isCheckoutOf says whether dir, asked now, is the top of a worktree of the
// repository at common with branch checked out. git's list may be out of date,
// and git run in a folder that is no worktree answers for one around it.
func isCheckoutOf(ctx context.Context, dir, common, branch string) bool {
	r := git.Repo{Dir: dir}
	top, err := r.TopLevel(ctx)
	if err != nil || !sameDir(top, dir) {
		return false
	}
	got, err := r.CommonDir(ctx)
	if err != nil || !sameDir(got, common) {
		return false
	}
	head, err := r.HeadBranch(ctx)
	return err == nil && head == branch
}

// sameDir compares the folders, not the text: a path may run through a symlink.
func sameDir(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// UnderRealPath refuses a target whose nearest existing ancestor, with
// symlinks resolved, is not under the real path of the main checkout.
func UnderRealPath(main, target string) error {
	realMain, err := filepath.EvalSymlinks(main)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", main, err)
	}
	p := target
	for {
		if _, err := os.Lstat(p); err == nil {
			break
		}
		next := filepath.Dir(p)
		if next == p {
			return fmt.Errorf("no existing ancestor of %s", target)
		}
		p = next
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", p, err)
	}
	rel, err := filepath.Rel(realMain, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("worktrees.root resolves to %s, outside the checkout %s: a project file may not point outside the checkout; set it in the global config", resolved, realMain)
	}
	return nil
}

// ResolveStart picks the commit a task starts from: the newer of local <base>
// and origin/<base>, local when they have diverged (said on warn).
func ResolveStart(ctx context.Context, repo git.Repo, base string, warn io.Writer) (sha, label string, err error) {
	if base == "HEAD" {
		sha, ok, err := repo.ResolveRef(ctx, "HEAD^{commit}")
		if err != nil {
			return "", "", err
		}
		if !ok {
			return "", "", fmt.Errorf("base branch %s does not exist", base)
		}
		return sha, "HEAD", nil
	}
	local, haveLocal, err := repo.ResolveRef(ctx, "refs/heads/"+base+"^{commit}")
	if err != nil {
		return "", "", err
	}
	remoteName := "origin/" + base
	remote, haveRemote, err := repo.ResolveRef(ctx, "refs/remotes/"+remoteName+"^{commit}")
	if err != nil {
		return "", "", err
	}
	switch {
	case !haveLocal && !haveRemote:
		return "", "", fmt.Errorf("base branch %s does not exist", base)
	case !haveRemote || local == remote:
		return local, "local", nil
	case !haveLocal:
		return remote, remoteName, nil
	}
	if ok, err := repo.IsAncestor(ctx, local, remote); err != nil {
		return "", "", err
	} else if ok {
		return remote, remoteName, nil
	}
	if ok, err := repo.IsAncestor(ctx, remote, local); err != nil {
		return "", "", err
	} else if !ok {
		_, _ = fmt.Fprintf(warn, "rig: local %s and %s have diverged: started from local %s\n", base, remoteName, base)
	}
	return local, "local", nil
}

// RollBack removes what a failed start made: the worktree if it exists (never
// with --force), then the branch if it exists and still points at base. It
// takes back nothing that existed before the add (branchExisted, pathExisted),
// and nothing at all when git says the branch or path already exists: another
// start won the race. It returns the message to print, which states only what
// was removed.
func RollBack(ctx context.Context, repo git.Repo, wt, branch, base string, branchExisted, pathExisted bool, cause error) string {
	if branchExisted || pathExisted || strings.Contains(cause.Error(), "already exists") {
		return fmt.Sprintf("%v (another start holds %s or %s: nothing was removed)", cause, wt, branch)
	}
	var removed []string
	done := func(note string) string {
		if len(removed) == 0 {
			return fmt.Sprintf("%v%s (nothing was removed)", cause, note)
		}
		return fmt.Sprintf("%v%s (removed again: %s)", cause, note, strings.Join(removed, " and "))
	}
	if _, err := os.Lstat(wt); err == nil {
		if rerr := repo.WorktreeRemove(ctx, wt); rerr != nil {
			return fmt.Sprintf("%v; and the worktree %s could not be removed again: %v", cause, wt, rerr)
		}
		removed = append(removed, "the worktree")
	}
	if ok, _ := repo.BranchExists(ctx, branch); ok {
		tip, _, _ := repo.ResolveRef(ctx, "refs/heads/"+branch)
		want, _, _ := repo.ResolveRef(ctx, base+"^{commit}")
		if tip == "" || tip != want {
			return done(fmt.Sprintf("; the branch %s was left: it is not at %s", branch, base))
		}
		if derr := repo.DeleteBranch(ctx, branch, true); derr != nil {
			return done(fmt.Sprintf("; and the branch %s could not be removed again: %v", branch, derr))
		}
		removed = append(removed, "the branch")
	}
	return done("")
}

// taskIDRE is the pattern cmd/rig applies to a task id (cmd/rig/branch.go).
var taskIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidTaskName says whether name may name a task worktree and branch: the
// rules `rig push` applies to a task id, so no "/", "\", ":" or "..".
func ValidTaskName(name string) bool {
	return taskIDRE.MatchString(name) && !strings.Contains(name, "..")
}

// FullCommitID reports whether s is a full commit id: exactly 40 (SHA-1) or 64
// (SHA-256) lowercase hex characters, as git prints it.
func FullCommitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// MainCheckoutBusy says why finish must not touch the main checkout: an
// operation in progress, or uncommitted changes to tracked files. Untracked
// files do not count. It returns "" when the checkout is free.
func MainCheckoutBusy(ctx context.Context, repo git.Repo) (string, error) {
	op, err := repo.Operation(ctx)
	if err != nil {
		return "", err
	}
	if op != "" {
		what := "a " + op
		if op == "sequencer" {
			what = "a cherry-pick or revert sequence"
		}
		return fmt.Sprintf("%s has %s in progress", filepath.Base(repo.Dir), what), nil
	}
	dirty, err := repo.TrackedDirty(ctx)
	if err != nil {
		return "", err
	}
	if dirty {
		return fmt.Sprintf("%s has uncommitted changes to tracked files", filepath.Base(repo.Dir)), nil
	}
	return "", nil
}

// WriteOwnsFile writes <worktree git dir>/kit-task.md for a store task and
// returns its path: a title line and an **Owns:** list of the task's globs.
func WriteOwnsFile(ctx context.Context, wt, slug, title string, globs []string) (string, error) {
	// A line break would start a new line in the file and could add Owns
	// globs the task's owns field does not hold.
	for _, v := range append([]string{title}, globs...) {
		if strings.ContainsAny(v, "\r\n") {
			return "", fmt.Errorf("write task file: title and owns values must not contain a newline: %q", v)
		}
	}
	gitDir, err := git.Repo{Dir: wt}.AbsGitDir(ctx)
	if err != nil {
		return "", fmt.Errorf("write task file: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s \u2014 %s\n\n**Owns:**\n", slug, title)
	for _, g := range globs {
		fmt.Fprintf(&b, "- %s\n", g)
	}
	p := filepath.Join(filepath.FromSlash(gitDir), "kit-task.md")
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		return "", fmt.Errorf("write task file: %w", err)
	}
	return filepath.ToSlash(p), nil
}

// DeleteMerged deletes branch, which was merged into base at sha, only while
// it is still at sha. Like `git branch -d` it keeps a branch a worktree has
// checked out, or whose commit base lacks; unlike it, it ignores the upstream.
func DeleteMerged(ctx context.Context, repo git.Repo, branch, base, sha string) error {
	wts, err := repo.Worktrees(ctx)
	if err != nil {
		return err
	}
	for _, w := range wts {
		if w.Branch == branch {
			return fmt.Errorf("%s is checked out at %s", branch, w.Path)
		}
	}
	if ok, err := repo.IsAncestor(ctx, sha, "refs/heads/"+base); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("%s is not in %s", sha, base)
	}
	return repo.DeleteBranchAt(ctx, branch, sha)
}
