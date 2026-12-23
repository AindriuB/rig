package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
)

const (
	taskStartUsage  = "usage: rig task start <slug> [--task-file <path>] [--json] [--repo <dir>]"
	taskFinishUsage = "usage: rig task finish <task> --sha <sha> [--json] [--repo <dir>]"

	// markerName is the file in a task worktree's private git directory that
	// ties it to its task file. The kit's owns-guard reads it.
	markerName = "kit-task"
)

// beforeWorktreeAdd runs just before git is asked to add the worktree. Tests
// use it to make another start win the race.
var beforeWorktreeAdd = func() {}

// writeMarker writes the marker file. Tests replace it to make it fail.
var writeMarker = os.WriteFile

// mainCheckout resolves --repo (or the cwd) to the repository's main
// checkout, never a linked worktree.
func (a *app) mainCheckout(ctx context.Context, repoFlag string) (git.Repo, error) {
	dir, err := a.repoDir(repoFlag)
	if err != nil {
		return git.Repo{}, err
	}
	wts, err := git.Repo{Dir: dir}.Worktrees(ctx)
	if err != nil {
		return git.Repo{}, err
	}
	if len(wts) == 0 {
		return git.Repo{}, fmt.Errorf("not a git working tree: %s", dir)
	}
	return git.Repo{Dir: filepath.FromSlash(wts[0].Path)}, nil
}

// mainWorktree is mainCheckout for task start and finish, which also work in a
// bare layout: there the linked worktree on the default branch plays the main
// checkout's part. top is the first worktree git lists. A non-zero code is the
// exit code, already printed.
func (a *app) mainWorktree(ctx context.Context, cmd, repoFlag string) (repo git.Repo, top string, code int) {
	dir, err := a.repoDir(repoFlag)
	if err != nil {
		return git.Repo{}, "", a.fail(cmd, "%v", err)
	}
	from := git.Repo{Dir: dir}
	wts, err := from.Worktrees(ctx)
	if err != nil {
		return git.Repo{}, "", a.fail(cmd, "%v", err)
	}
	if len(wts) == 0 {
		return git.Repo{}, "", a.fail(cmd, "not a git working tree: %s", dir)
	}
	main, branch, err := task.MainWorktree(ctx, from, wts)
	switch {
	case err != nil:
		return git.Repo{}, "", a.fail(cmd, "%v", err)
	case main != "":
		return git.Repo{Dir: main}, filepath.FromSlash(wts[0].Path), 0
	case branch == "":
		return git.Repo{}, "", a.refuse(cmd, "the bare repository has no default branch: nothing changed. Point its HEAD at a branch, then run again.")
	}
	return git.Repo{}, "", a.refuse(cmd, "no worktree has %s checked out: nothing changed. Add one (git worktree add <dir> %s), then run again.", branch, branch)
}

// taskStart implements `rig task start`: it makes the task's worktree and
// branch and ties the worktree to its task file.
//
// Exit 0: made. Exit 1: refused (no task file, or the path or branch is
// taken); nothing was created. Exit 2: usage, or an error; whatever was half
// made is removed again.
func (a *app) taskStart(ctx context.Context, args []string) int {
	const cmd = "task start"
	fs := newFlags()
	repoFlag, taskFlag := fs.str("--repo"), fs.str("--task-file")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail(cmd, "%s", taskStartUsage)
	}
	slug := pos[0]
	if !task.ValidTaskName(slug) {
		return a.failUsage(cmd, "%q is not a task id", slug)
	}
	repo, top, code := a.mainWorktree(ctx, cmd, *repoFlag)
	if code != 0 {
		return code
	}
	main := repo.Dir

	// A handle the store knows names a task with its own slug. Its branch is the
	// one it records, unless a <slug>.md task file exists: that task is a
	// file-based one and keeps task/<slug>.
	branch := "task/" + slug
	storeBranch := ""
	var st *store.Task
	if t, w, ok, code := a.storeTask(ctx, cmd, main, slug); code != 0 {
		return code
	} else if ok {
		if !task.ValidTaskName(t.Slug) {
			return a.fail(cmd, "task %s has slug %q, which is not a task id", t.Short, t.Slug)
		}
		st, slug = &t, t.Slug
		storeBranch = w.branch(t)
	}

	taskFile, code := a.startTaskFile(ctx, cmd, repo, top, slug, *taskFlag, st)
	if code != 0 {
		return code
	}
	if st != nil && storeBranch != "" {
		want := slug + ".md"
		if _, _, has, err := findTaskFile(ctx, repo, func(name string) bool { return name == want }); err != nil {
			return a.fail(cmd, "%v", err)
		} else if !has {
			branch = storeBranch
		}
	}

	remote, _ := repo.RemoteURL(ctx, "origin")
	layers, err := config.Open(config.Options{Root: main, Remote: remote})
	if err != nil {
		return a.fail(cmd, "read config: %v", err)
	}
	root, err := layers.WorktreesRoot()
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	if !filepath.IsAbs(root) {
		root = filepath.Join(main, root)
	}
	if v, ok := layers.Get(config.KeyWorktreesRoot); !ok || v.Scope == config.ScopeLocal || v.Scope == config.ScopeRigJSON || v.Scope == config.ScopeDefault {
		if err := task.UnderRealPath(main, filepath.Join(root, filepath.Base(main), slug)); err != nil {
			return a.fail(cmd, "%v", err)
		}
	}
	wt := filepath.Join(root, filepath.Base(main), slug)

	if _, err := os.Lstat(wt); err == nil {
		return a.refuse(cmd, "worktree already exists: %s (another agent may hold it)", wt)
	}
	if ok, err := repo.BranchExists(ctx, branch); err != nil {
		return a.fail(cmd, "%v", err)
	} else if ok {
		return a.refuse(cmd, "branch already exists: %s: reuse it or pick a new task id", branch)
	}

	base, err := task.BaseBranch(ctx, repo)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	_ = repo.Fetch(ctx, "origin", base) // best effort
	sha, label, err := task.ResolveStart(ctx, repo, base, a.stderr)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return a.fail(cmd, "%v", err)
	}
	beforeWorktreeAdd()
	// What existed before the add is not ours to take back.
	_, statErr := os.Lstat(wt)
	pathExisted := statErr == nil
	branchExisted, _ := repo.BranchExists(ctx, branch)
	if err := repo.WorktreeAdd(ctx, wt, branch, sha); err != nil {
		// git may have made the branch and worktree before it failed (a
		// post-checkout hook, a timeout): take back only what is ours.
		return a.fail(cmd, "%s", task.RollBack(ctx, repo, wt, branch, sha, branchExisted, pathExisted, err))
	}

	if taskFile == "" {
		// A store task with an owns field and no task file: generate one.
		gen, err := task.WriteOwnsFile(ctx, wt, slug, st.Title, stringList(st.Fields[a.ownsFieldName(ctx, main)]))
		if err != nil {
			return a.fail(cmd, "%s", task.RollBack(ctx, repo, wt, branch, sha, false, false, err))
		}
		taskFile = gen
	}
	marked := filepath.ToSlash(taskFile)
	if err := a.mark(ctx, wt, marked); err != nil {
		// Never leave a worktree that owns-guard would treat as unguarded.
		return a.fail(cmd, "%s", task.RollBack(ctx, repo, wt, branch, sha, false, false, err))
	}

	if *asJSON {
		return a.printJSON(map[string]string{"worktree": wt, "branch": branch, "base": base, "baseSha": sha, "taskFile": marked})
	}
	_, _ = fmt.Fprintf(a.stdout, "WORKTREE: %s\nBRANCH:   %s\nBASE:     %s @ %s (%s)\nOWNS:     enforced from %s\n", wt, branch, base, sha[:7], label, marked)
	return 0
}

// storeTask looks handle up in the task store. ok is false for a handle the
// store does not know (or a repository with no usable store), which starts as
// a plain slug. A non-zero code is the exit code, already printed.
func (a *app) storeTask(ctx context.Context, cmd, main, handle string) (t store.Task, w *work, ok bool, code int) {
	w, err := a.openWorkPlain(ctx, main, false)
	if err != nil || w == nil || w.wf == nil {
		return store.Task{}, nil, false, 0
	}
	t, err = w.st.Task(ctx, handle)
	if errors.Is(err, store.ErrNotFound) {
		return store.Task{}, nil, false, 0
	}
	if err != nil {
		return store.Task{}, nil, false, a.storeFail(cmd, err)
	}
	return t, w, true, 0
}

// ownsFieldName is the workflow's owns field, "owns" when it declares none.
func (a *app) ownsFieldName(ctx context.Context, main string) string {
	if w, err := a.openWorkPlain(ctx, main, false); err == nil && w != nil && w.wf != nil {
		if n := w.ownsField(); n != "" {
			return n
		}
	}
	return "owns"
}

// startTaskFile finds the task file for slug: --task-file, else (for a store
// task) its spec field, else the exact <slug>.md the shared lookup finds. For
// a store task with an owns field and no file it returns "" and the caller
// generates one. A non-zero code is the exit code, and the reason is already
// printed.
func (a *app) startTaskFile(ctx context.Context, cmd string, repo git.Repo, top, slug, flag string, t *store.Task) (string, int) {
	if flag != "" {
		p := flag
		if !filepath.IsAbs(p) {
			p = filepath.Join(a.cwd, p)
		}
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			return "", a.refuse(cmd, "--task-file %s is not a file", flag)
		}
		return filepath.Clean(p), 0
	}
	if t != nil {
		if spec, _ := t.Fields["spec"].(string); spec != "" {
			if p, ok := a.specFile(ctx, repo, top, spec); ok {
				return p, 0
			}
		}
	}
	want := slug + ".md"
	p, _, ok, err := findTaskFile(ctx, repo, func(name string) bool { return name == want })
	if err != nil {
		return "", a.fail(cmd, "%v", err)
	}
	if ok {
		return p, 0
	}
	if t != nil {
		if len(stringList(t.Fields[a.ownsFieldName(ctx, repo.Dir)])) > 0 {
			return "", 0
		}
		return "", a.refuse(cmd, "task %s has no task file and no owns field; pass --task-file <path> or run rig task set %s --field owns=<glob>", slug, slug)
	}
	return "", a.refuse(cmd, "no task file %s in docs/plan/tasks of %s or of its workspace; pass --task-file <path>", want, repo.Dir)
}

// specFile resolves a spec field to an existing file, relative to the places
// findTaskFile looks in, in the same order. top is the first worktree git lists.
func (a *app) specFile(ctx context.Context, repo git.Repo, top, spec string) (string, bool) {
	if filepath.IsAbs(spec) {
		if fi, err := os.Stat(spec); err == nil && fi.Mode().IsRegular() {
			return filepath.Clean(spec), true
		}
		return "", false
	}
	roots := ownFolders(repo.Dir, top)
	if ws, ok := workspaceMain(ctx, top); ok {
		roots = append(roots, ws)
	}
	for _, r := range roots {
		p := filepath.Join(r, filepath.FromSlash(spec))
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, true
		}
	}
	return "", false
}

// mark writes the marker: one line, the task file's path, in the worktree's
// private git directory, where it is never committed.
func (a *app) mark(ctx context.Context, wt, taskFile string) error {
	gitDir, err := git.Repo{Dir: wt}.AbsGitDir(ctx)
	if err != nil {
		return fmt.Errorf("write marker: %w", err)
	}
	if err := writeMarker(filepath.Join(filepath.FromSlash(gitDir), markerName), []byte(taskFile+"\n"), 0o644); err != nil {
		return fmt.Errorf("write marker: %w", err)
	}
	return nil
}

// refuse prints a refusal and returns exit code 1.
func (a *app) refuse(cmd, format string, v ...any) int {
	_, _ = fmt.Fprintf(a.stderr, "rig %s: %s\n", cmd, fmt.Sprintf(format, v...))
	return 1
}

// finishOut is what `rig task finish --json` prints.
type finishOut struct {
	Merged  finishMerged `json:"merged"`
	Kept    *finishKept  `json:"kept,omitempty"`
	Removed string       `json:"removed,omitempty"`
}

type finishMerged struct {
	Branch string `json:"branch"`
	Sha    string `json:"sha"`
	Base   string `json:"base"`
}

type finishKept struct {
	Worktree string `json:"worktree"`
	Reason   string `json:"reason"`
}

// taskFinish implements `rig task finish`: it merges exactly the commit that
// was verified into the default branch, then removes the task's worktree.
//
// Exit 0: merged (the worktree is kept, with the reason, when it could not be
// removed). Exit 1: refused, with nothing changed, or a conflict, aborted.
// Exit 2: usage or another error.
func (a *app) taskFinish(ctx context.Context, args []string) int {
	const cmd = "task finish"
	fs := newFlags()
	repoFlag, sha := fs.str("--repo"), fs.str("--sha")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 || *sha == "" {
		return a.fail(cmd, "%s", taskFinishUsage)
	}
	if !task.FullCommitID(*sha) {
		return a.failUsage(cmd, "--sha must be the full commit id (40 or 64 lowercase hex characters), not %s", *sha)
	}
	taskName := strings.TrimPrefix(pos[0], "task/")
	if !task.ValidTaskName(taskName) {
		return a.failUsage(cmd, "%q is not a task id", pos[0])
	}
	repo, _, code := a.mainWorktree(ctx, cmd, *repoFlag)
	if code != 0 {
		return code
	}

	wt, branch, code := a.finishWorktree(ctx, cmd, repo, taskName)
	if code != 0 {
		return code
	}
	if n, err := (git.Repo{Dir: wt}).DirtyCount(ctx); err != nil {
		return a.fail(cmd, "%v", err)
	} else if n > 0 {
		return a.refuse(cmd, "uncommitted changes in %s: the implementer did not finish", wt)
	}
	// CommitOf only separates "not a commit" from "untested"; the value
	// compared with the tip is the text the caller gave.
	_, ok, err := repo.CommitOf(ctx, *sha)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	if !ok {
		return a.refuse(cmd, "%s is not a commit in %s", *sha, filepath.Base(repo.Dir))
	}
	tip, _, err := repo.ResolveRef(ctx, "refs/heads/"+branch)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	if tip != *sha {
		return a.refuse(cmd, "%s is at %s, but /verify passed %s. The new commits are untested: run /verify again.", branch, short(tip), short(*sha))
	}
	base, err := task.MergeBase(ctx, repo)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	if base == "" {
		return a.refuse(cmd, "the main checkout is on no branch and there is no default branch to merge into: nothing changed. Check out a branch, then run finish again.")
	}

	if why, err := task.MainCheckoutBusy(ctx, repo); err != nil {
		return a.fail(cmd, "%v", err)
	} else if why != "" {
		return a.refuse(cmd, "%s: nothing changed. Clean it up, then run finish again.", why)
	}
	if err := repo.Checkout(ctx, base); err != nil {
		return a.refuse(cmd, "cannot switch the main checkout to %s: %v", base, err)
	}
	msg := fmt.Sprintf("merge %s: %s @ %s", taskName, branch, short(*sha))
	if err := repo.MergeNoFF(ctx, msg, *sha); err != nil {
		if errors.Is(err, git.ErrMergeConflict) {
			return a.refuse(cmd, "merge conflict on %s: aborted, nothing changed. Resolve by hand.", branch)
		}
		return a.fail(cmd, "%v", err)
	}

	out := finishOut{Merged: finishMerged{Branch: branch, Sha: *sha, Base: base}}
	// The tip may have moved while the merge ran. If so, keep the worktree and
	// the branch: the extra commits are not merged and must not be lost.
	if now, _, err := repo.ResolveRef(ctx, "refs/heads/"+branch); err != nil || now != *sha {
		out.Kept = &finishKept{Worktree: wt, Reason: "branch moved during the merge; its new commits are not merged"}
		return a.printFinish(out, *asJSON, "%s", out.Kept.Reason)
	}
	if err := repo.WorktreeRemove(ctx, wt); err != nil {
		reason := fmt.Sprintf("worktree remove failed: %v; close programs using it, then git worktree remove %s", err, wt)
		out.Kept = &finishKept{Worktree: wt, Reason: reason}
		return a.printFinish(out, *asJSON, "%s", reason)
	}
	out.Removed = wt
	if err := task.DeleteMerged(ctx, repo, branch, base, *sha); err != nil {
		a.printFinish(out, *asJSON, "")
		return a.fail(cmd, "merged and removed the worktree, but the branch was not deleted: %v", err)
	}
	if err := repo.RemoveBranchConfig(ctx, branch); err != nil {
		_, _ = fmt.Fprintf(a.stderr, "rig %s: deleted %s, but not its config: %v\n", cmd, branch, err)
	}
	return a.printFinish(out, *asJSON, "")
}

// printFinish prints the outcome: JSON, or the MERGED line followed by KEPT
// (with the reason) or REMOVED.
func (a *app) printFinish(out finishOut, asJSON bool, format string, v ...any) int {
	if asJSON {
		return a.printJSON(out)
	}
	_, _ = fmt.Fprintf(a.stdout, "MERGED: %s @ %s -> %s\n", out.Merged.Branch, short(out.Merged.Sha), out.Merged.Base)
	if out.Kept != nil {
		_, _ = fmt.Fprintf(a.stdout, "KEPT:   %s (%s)\n", out.Kept.Worktree, fmt.Sprintf(format, v...))
		return 0
	}
	_, _ = fmt.Fprintf(a.stdout, "REMOVED: %s\n", out.Removed)
	return 0
}

// finishWorktree finds the task's worktree and branch in `git worktree list`:
// the worktree whose directory name is exactly task wins, else the one whose
// name starts with "<task>-". Several is a refusal that lists them.
func (a *app) finishWorktree(ctx context.Context, cmd string, repo git.Repo, task string) (wt, branch string, code int) {
	wts, err := repo.Worktrees(ctx)
	if err != nil {
		return "", "", a.fail(cmd, "%v", err)
	}
	var exact *git.Worktree
	var matches []git.Worktree
	for i, w := range wts {
		if i == 0 || filepath.FromSlash(w.Path) == repo.Dir {
			continue // the main checkout, and a bare layout's main worktree
		}
		name := filepath.Base(filepath.FromSlash(w.Path))
		switch {
		case name == task:
			exact = &wts[i]
		case strings.HasPrefix(name, task+"-"):
			matches = append(matches, w)
		}
	}
	var found git.Worktree
	switch {
	case exact != nil:
		found = *exact
	case len(matches) == 1:
		found = matches[0]
	case len(matches) > 1:
		paths := make([]string, len(matches))
		for i, m := range matches {
			paths[i] = filepath.FromSlash(m.Path)
		}
		return "", "", a.refuse(cmd, "task %s matches more than one worktree; pass the full name: %s", task, strings.Join(paths, " "))
	default:
		return "", "", a.refuse(cmd, "no worktree for task %s under %s", task, filepath.Base(repo.Dir))
	}
	if found.Branch == "" {
		return "", "", a.refuse(cmd, "the worktree %s has no branch checked out", found.Path)
	}
	return filepath.FromSlash(found.Path), found.Branch, 0
}

func fullCommitID(s string) bool { return task.FullCommitID(s) }

func rollBack(ctx context.Context, repo git.Repo, wt, branch, base string, branchExisted, pathExisted bool, cause error) string {
	return task.RollBack(ctx, repo, wt, branch, base, branchExisted, pathExisted, cause)
}
