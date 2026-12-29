package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/repos"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/gitref"
)

// openStore is app.store's default: the git-ref store of the repository that
// contains dir, stamping events with a.now and a.actor.
func (a *app) openStore(ctx context.Context, dir string) (store.Store, error) {
	repo := git.Repo{Dir: dir}
	if _, err := repo.CommonDir(ctx); err != nil {
		return nil, fmt.Errorf("open store: %s is not in a git repository: %w", dir, err)
	}
	opts := store.Options{Now: a.now, Actor: a.actor(ctx, dir), Once: a.onceKey, Damaged: a.reportDamaged, Wrote: a.recordRepo}
	st, err := gitref.Open(repo, opts)
	if err != nil {
		return nil, err
	}
	if opts.Cause = a.hookCause(ctx, st, repo); opts.Cause == nil {
		return st, nil
	}
	return gitref.Open(repo, opts)
}

// recordRepo notes under ~/.rig/repos that the repository uses rig. The write
// has already succeeded, so a failure here is dropped without a word.
func (a *app) recordRepo(commonDir string) {
	if home, err := a.homeDir(); err == nil {
		_ = repos.Record(filepath.Join(home, ".rig"), commonDir)
	}
}

// reported holds the damaged refs already named. One app is one command, so a
// command that reads or opens the store many times names each ref once.
var reported sync.Map

type reportedRef struct {
	a   *app
	ref string
}

func (a *app) reportDamaged(ref string) {
	if _, done := reported.LoadOrStore(reportedRef{a, ref}, true); !done && a.stderr != nil {
		_, _ = fmt.Fprintf(a.stderr, "rig: %s cannot be read; it is left out\n", ref)
	}
}

// actor is who events record: --actor or --role, else $RIG_ACTOR, else git's user.name for the
// repository at dir, else "unknown".
func (a *app) actor(ctx context.Context, dir string) string {
	if a.actorFlag != "" {
		return a.actorFlag
	}
	if v := strings.TrimSpace(a.getenv("RIG_ACTOR")); v != "" {
		return v
	}
	name, err := git.Repo{Dir: dir}.UserName(ctx)
	if v := strings.TrimSpace(name); err == nil && v != "" {
		return v
	}
	return "unknown"
}
