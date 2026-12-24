package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
)

// push implements `rig push <task-id|branch> [--worktree <path>]`.
//
// Exit 0: pushed. Exit 1: git ran and the push failed. Exit 2: refused, and
// git push was never run.
//
// The command line is not a git command line. It takes one task id or branch
// and one optional worktree; every other option is refused, so there is no
// spelling of force, tags, a refspec or another remote to let through. What
// survives the checks reaches git as an argument vector.
func (a *app) push(ctx context.Context, args []string) int {
	refuse := func(format string, v ...any) int {
		_, _ = fmt.Fprintf(a.stderr, "rig push: refused: %s\n", fmt.Sprintf(format, v...))
		return 2
	}
	var target, wt string
	targets := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--worktree":
			if i+1 >= len(args) {
				return refuse("--worktree needs a path")
			}
			i++
			wt = args[i]
		case strings.HasPrefix(arg, "--worktree="):
			wt = strings.TrimPrefix(arg, "--worktree=")
		case strings.HasPrefix(arg, "-"):
			name, _, _ := strings.Cut(arg, "=")
			return refuse("option %s is not allowed; rig push takes one task id or branch, and --worktree <path>", shownOption(name))
		default:
			target = arg
			targets++
		}
	}
	if targets != 1 || target == "" {
		return refuse("give exactly one task id or branch")
	}
	if wt == "" {
		wt = a.cwd
	}
	if fi, err := os.Stat(wt); err != nil || !fi.IsDir() {
		return refuse("no such directory: %s", wt)
	}
	repo := git.Repo{Dir: wt}
	top, err := repo.TopLevel(ctx)
	if err != nil {
		return refuse("not a git working tree: %s", wt)
	}
	layers, err := openLayersAt(ctx, top, a.homeDir)
	if err != nil {
		return refuse("%v", err)
	}
	prefixes := config.DefaultPushPrefixes
	if v, ok := layers.Get(config.KeyPushPrefixes); ok {
		if l, ok := v.Value.([]string); ok {
			prefixes = l
		}
	}

	branch := target
	if !strings.Contains(target, "/") {
		found := false
		if branch, found, err = a.storeBranch(ctx, repo, top, target); err != nil {
			return refuse("%v", err)
		}
		if !found {
			if branch, err = taskBranch(ctx, repo, target); err != nil {
				return refuse("%v", err)
			}
		}
	}
	if err := checkBranch(branch, prefixes); err != nil {
		return refuse("%v", err)
	}
	if def, _ := repo.DefaultBranch(ctx); def != "" && branch == def {
		return refuse("%s is the default branch", branch)
	}
	if ok, err := repo.BranchExists(ctx, branch); err != nil {
		return refuse("%v", err)
	} else if !ok {
		return refuse("no local branch %s", branch)
	}

	// Last check: without a remote, git would take "origin" for an address.
	urls, err := repo.PushURLs(ctx, "origin")
	const lineBreak = `the address of the remote origin has a line break in it; set it again with "git remote %s origin <url>"`
	switch {
	case errors.Is(err, git.ErrRemoteGroup):
		return refuse("a group of remotes is also called origin, and git would push to that group; " +
			"rename or remove remotes.origin in your git config")
	case errors.Is(err, git.ErrPushLineBreak): // before ErrLineBreak, which it wraps
		return refuse(lineBreak, "set-url --push")
	case errors.Is(err, git.ErrLineBreak):
		return refuse(lineBreak, "set-url")
	case errors.Is(err, git.ErrNoRemote):
		return refuse(`there is no remote called origin; add one with "git remote add origin <url>"`)
	case errors.Is(err, git.ErrNoURL):
		return refuse(`the remote origin has no URL; set one with "git remote set-url origin <url>"`)
	case err != nil:
		return refuse("%v", err)
	}

	if err := repo.Push(ctx, "origin", branch, urls...); err != nil {
		_, _ = fmt.Fprintf(a.stderr, "rig push: %s: %v\n", branch, err)
		return 1
	}
	_, _ = fmt.Fprintf(a.stdout, "pushed %s to origin\n", branch)
	return 0
}

// storeBranch is the branch of the store task that target names exactly (a
// ULID, short id or slug): task/<slug> when a task file <slug>.md exists,
// else the branch the task records, else the workflow's template, else
// task/<slug>. found is false when no store task matches, and
// the caller falls back to the task-file lookup. Any other store error is
// returned. The branch still goes through every check in push.
func (a *app) storeBranch(ctx context.Context, repo git.Repo, dir, target string) (branch string, found bool, err error) {
	open := a.store
	if open == nil {
		open = a.openStore
	}
	st, err := open(ctx, dir)
	if err != nil {
		return "", false, err
	}
	tasks, err := st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return "", false, err
	}
	// An external issue key is not a name for a branch: match on the task's
	// own id, short id or slug only.
	for i := range tasks {
		tasks[i].External = nil
	}
	t, err := store.Resolve(target, tasks)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, nil
	}
	if errors.Is(err, store.ErrAmbiguous) {
		// Several store tasks share the handle: only a task file named exactly
		// <target>.md settles it, and then the branch is task/<target>.
		exact := target + ".md"
		if _, inWorkspace, ok, ferr := findTaskFile(ctx, repo, func(name string) bool { return name == exact }); ferr != nil {
			return "", false, ferr
		} else if ok {
			if b := "task/" + target; !inWorkspace || hasBranch(ctx, repo, b) {
				return b, true, nil
			}
		}
		return "", false, err
	}
	if err != nil {
		return "", false, err
	}
	// A task file named exactly <slug>.md makes the branch task/<slug>, the
	// same answer taskBranch gives; only a task without one uses its record.
	exact := t.Slug + ".md"
	if _, inWorkspace, ok, err := findTaskFile(ctx, repo, func(name string) bool { return name == exact }); err != nil {
		return "", false, err
	} else if ok {
		if b := "task/" + t.Slug; !inWorkspace || hasBranch(ctx, repo, b) {
			return b, true, nil
		}
	}
	if b := t.Branch; b != "" {
		return b, true, nil
	}
	// A workflow that will not load only loses the template: the fallback is
	// task/<slug>.
	if wf, _, _ := a.loadWorkflow(ctx, dir); wf != nil {
		if b := wf.BranchFor(t); b != "" {
			return b, true, nil
		}
	}
	return "task/" + t.Slug, true, nil
}
