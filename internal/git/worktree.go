package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/proc"
)

// fetchTimeout bounds the best-effort fetch `rig task start` makes.
const fetchTimeout = time.Minute

// ErrMergeConflict reports a merge that conflicted. The merge has been
// aborted: the working tree and the branch are as they were.
var ErrMergeConflict = errors.New("merge conflict")

// Fetch updates origin's tracking ref for one branch. Callers that treat it as
// best effort ignore the error.
func (r Repo) Fetch(ctx context.Context, remote, branch string) error {
	if strings.HasPrefix(remote, "-") || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("git fetch: invalid remote or branch")
	}
	args := []string{"fetch", "--quiet", remote, branch}
	res, err := r.run(ctx, fetchTimeout, args...)
	if err != nil {
		return wrap(args, res, err)
	}
	return nil
}

// WorktreeAdd creates a worktree at path on a new branch started at base.
func (r Repo) WorktreeAdd(ctx context.Context, path, branch, base string) error {
	// No timeout: the checkout runs the post-checkout hook, as wt-new.sh allows.
	args := []string{"worktree", "add", "-b", branch, "--", path, base}
	res, err := r.run(ctx, 0, args...)
	if err != nil {
		return wrap(args, res, err)
	}
	return nil
}

// WorktreeRemove removes the worktree at path, never with --force. The error
// is one line: git's first line of complaint.
func (r Repo) WorktreeRemove(ctx context.Context, path string) error {
	args := []string{"worktree", "remove", "--", path}
	res, err := r.run(ctx, queryTimeout, args...)
	if err == nil {
		return nil
	}
	var ee *proc.ExitError
	if errors.As(err, &ee) {
		first, _, _ := strings.Cut(strings.TrimSpace(string(res.Stderr)), "\n")
		if first = strings.TrimSpace(first); first != "" {
			return errors.New(first)
		}
	}
	return wrap(args, res, err)
}

// FetchPrune runs `git fetch --prune <remote>`.
func (r Repo) FetchPrune(ctx context.Context, remote string) error {
	if remote == "" || strings.HasPrefix(remote, "-") {
		return fmt.Errorf("git fetch: invalid remote %q", remote)
	}
	args := []string{"fetch", "--quiet", "--prune", remote}
	res, err := r.run(ctx, fetchTimeout, args...)
	if err != nil {
		return wrap(args, res, err)
	}
	return nil
}

// WorktreePrune drops the records of worktrees whose folders are gone.
func (r Repo) WorktreePrune(ctx context.Context) error {
	_, err := r.out(ctx, "worktree", "prune")
	return err
}

// AbsGitDir is the absolute path of this working tree's own git directory,
// which for a linked worktree is private to it.
func (r Repo) AbsGitDir(ctx context.Context) (string, error) {
	return r.out(ctx, "rev-parse", "--absolute-git-dir")
}

// CommitOf resolves rev to a commit id; ok is false when it is not a commit.
func (r Repo) CommitOf(ctx context.Context, rev string) (oid string, ok bool, err error) {
	if rev == "" || strings.HasPrefix(rev, "-") {
		return "", false, nil
	}
	return r.ResolveRef(ctx, rev+"^{commit}")
}

// HeadBranch is the checked-out branch, or "" on a detached HEAD. Unlike
// `symbolic-ref --short`, it never says "heads/x" when a tag is also named x.
func (r Repo) HeadBranch(ctx context.Context) (string, error) {
	res, err := r.run(ctx, queryTimeout, "symbolic-ref", "--quiet", "HEAD")
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return "", nil
	}
	if err != nil {
		return "", wrap([]string{"symbolic-ref"}, res, err)
	}
	return strings.TrimPrefix(strings.TrimSpace(string(res.Stdout)), "refs/heads/"), nil
}

// Checkout switches the working tree to a branch. It uses `git switch`, which
// refuses a tag or commit where `git checkout` would detach HEAD on it.
func (r Repo) Checkout(ctx context.Context, branch string) error {
	if strings.HasPrefix(branch, "-") {
		return fmt.Errorf("git switch: invalid branch %q", branch)
	}
	_, err := r.out(ctx, "switch", "--quiet", branch)
	return err
}

// MergeNoFF merges the commit sha into the checked-out branch with a merge
// commit and the given message. No timeout applies: a merge runs hooks, as
// the kit's wt-merge.sh does. On any failure it aborts a merge left under way.
// A conflict returns ErrMergeConflict; any other failure returns an error that
// carries git's own reason, and says so if the abort itself failed.
func (r Repo) MergeNoFF(ctx context.Context, message, sha string) error {
	if strings.HasPrefix(sha, "-") {
		return fmt.Errorf("git merge: invalid commit %q", sha)
	}
	args := []string{"merge", "--no-ff", "-m", message, sha}
	res, err := r.run(ctx, 0, args...)
	if err == nil {
		return nil
	}
	var ee *proc.ExitError
	if !errors.As(err, &ee) {
		return wrap(args, res, err)
	}
	conflict := false
	if unmerged, uerr := r.out(ctx, "diff", "--name-only", "--diff-filter=U"); uerr == nil && unmerged != "" {
		conflict = true
	}
	var abortErr error
	if _, ok, _ := r.ResolveRef(ctx, "MERGE_HEAD"); ok {
		if _, aerr := r.run(ctx, 0, "merge", "--abort"); aerr != nil {
			abortErr = aerr
		}
	}
	reason := tail(res.Stderr, 3)
	if reason == "" {
		reason = tail(res.Stdout, 3)
	}
	switch {
	case abortErr != nil:
		return fmt.Errorf("git merge failed (%s) and git merge --abort failed too (%w): the main checkout may be mid-merge", reason, abortErr)
	case conflict:
		return ErrMergeConflict
	}
	return fmt.Errorf("git merge: %s: %w", reason, err)
}

// DeleteBranch deletes a local branch: with -d, which refuses an unmerged
// one, or with -D when force is set.
func (r Repo) DeleteBranch(ctx context.Context, branch string, force bool) error {
	flag := "-d"
	if force {
		flag = "-D"
	}
	if strings.HasPrefix(branch, "-") {
		return fmt.Errorf("git branch: invalid branch %q", branch)
	}
	_, err := r.out(ctx, "branch", flag, "--", branch)
	return err
}

// tail is the last n non-empty lines of b, joined on one line.
func tail(b []byte, n int) string {
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "; ")
}

// RemoveBranchConfig drops the branch.<branch>.* config, as `git branch -d`
// does. Having none is not an error.
func (r Repo) RemoveBranchConfig(ctx context.Context, branch string) error {
	_, err := r.out(ctx, "config", "--remove-section", "branch."+branch)
	if err != nil && strings.Contains(err.Error(), "no such section") {
		return nil
	}
	return err
}
