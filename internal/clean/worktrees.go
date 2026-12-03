package clean

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/AindriuB/rig/internal/git"
)

func (s *sweep) worktrees() error {
	for i, w := range s.wts {
		if i == 0 || w.Bare || w.Prunable {
			continue
		}
		if s.single && w.Branch != s.in.Opts.Branch {
			continue
		}
		if err := s.doWorktree(w); err != nil {
			return err
		}
	}
	return nil
}

func (s *sweep) doWorktree(w git.Worktree) error {
	rp := realPath(w.Path)
	it := Item{Kind: KindWorktree, Path: w.Path, Branch: w.Branch, Tip: w.Head}
	switch {
	case within(s.realCurrent, rp):
		s.keep(it, "current-checkout", "")
		return nil
	case w.Detached || w.Branch == "":
		s.keep(it, "detached", "")
		return nil
	case w.Branch == s.in.Default:
		s.keep(it, "default-branch", "")
		return nil
	}
	t := s.taskFor(w.Branch)
	if t == nil {
		s.keep(it, "not-rig-task", "")
		return nil
	}
	it.Task = t.Slug
	v, err := s.prove(t, w.Head)
	if err != nil {
		return err
	}
	it.Proof, it.Unlanded = v.proof, v.unlanded
	if v.reason != "" {
		msg := ""
		if v.reason == "task-open" {
			msg = "move the task to merged first"
		}
		s.keep(it, v.reason, msg)
		return nil
	}
	if reason, msg, ign := s.guards(w, rp); reason != "" {
		it.Ignored = ign
		s.keep(it, reason, msg)
		return nil
	}
	if !s.in.Opts.NoSizes {
		it.Bytes, _ = dirStats(w.Path)
	}
	if !s.apply {
		// Preview treats a planned removal as done, as --apply would after it succeeds.
		s.removed[pathKey(rp)] = true
		it.Action = ActionRemove
		s.add(it)
		s.settleBranch(it, v.strong)
		return nil
	}
	s.hook(it)
	if reason, msg, ign := s.recheck(w); reason != "" {
		it.Ignored = ign
		s.keep(it, reason, msg)
		return nil
	}
	if err := s.main.WorktreeRemove(s.ctx, w.Path); err != nil {
		s.keep(it, "git-refused", err.Error())
		return nil
	}
	s.removed[pathKey(rp)] = true
	it.Action = ActionRemove
	s.add(it)
	s.settleBranch(it, v.strong)
	return nil
}

// guards runs the listing-time guards in order and returns the first failure.
func (s *sweep) guards(w git.Worktree, rp string) (reason, msg string, ign []IgnoredPath) {
	o := s.in.Opts
	switch {
	case s.kept(w.Branch):
		return "keep", "", nil
	case w.Locked:
		return "locked", w.LockedReason, nil
	case o.SHA != "" && o.SHA != w.Head:
		return "moved", "tip is not " + o.SHA, nil
	}
	repo := git.Repo{Dir: w.Path}
	if r, m := s.busyDirty(repo); r != "" {
		return r, m, nil
	}
	if s.recent(repo) {
		return "recent", "", nil
	}
	if r, m, ign := s.ignoredGuard(repo); r != "" {
		return r, m, ign
	}
	if r := s.openGuard(rp); r != "" {
		return r, "", nil
	}
	return "", "", nil
}

// recheck is the † guards again, just before the removal.
func (s *sweep) recheck(w git.Worktree) (reason, msg string, ign []IgnoredPath) {
	tip, ok, err := s.main.ResolveRef(s.ctx, "refs/heads/"+w.Branch)
	if err != nil {
		return "git-refused", err.Error(), nil
	}
	if !ok || tip != w.Head || (s.in.Opts.SHA != "" && s.in.Opts.SHA != tip) {
		return "moved", "", nil
	}
	repo := git.Repo{Dir: w.Path}
	// The worktree's own HEAD must still be the listed branch at the listed tip.
	if b, err := repo.CurrentBranch(s.ctx); err != nil {
		return "git-refused", err.Error(), nil
	} else if b != w.Branch {
		return "moved", "HEAD is no longer on " + w.Branch, nil
	}
	if h, ok, err := repo.ResolveRef(s.ctx, "HEAD"); err != nil {
		return "git-refused", err.Error(), nil
	} else if !ok || h != w.Head {
		return "moved", "HEAD moved since listing", nil
	}
	if r, m := s.busyDirty(repo); r != "" {
		return r, m, nil
	}
	return s.ignoredGuard(repo)
}

// busyDirty checks busy, then dirty. Dirty counts untracked files whatever
// status.showUntrackedFiles says.
func (s *sweep) busyDirty(repo git.Repo) (reason, msg string) {
	op, err := repo.Operation(s.ctx)
	if err != nil {
		return "git-refused", err.Error()
	}
	if op != "" {
		return "busy", op + " in progress"
	}
	n, err := repo.DirtyCountAll(s.ctx)
	if err != nil {
		return "git-refused", err.Error()
	}
	if n > 0 {
		return "dirty", fmt.Sprintf("%d changed or untracked paths", n)
	}
	return "", ""
}

// recent reports a worktree whose own HEAD, index or HEAD log changed within MinAge.
func (s *sweep) recent(repo git.Repo) bool {
	if s.in.Opts.MinAge <= 0 {
		return false
	}
	dir, err := repo.AbsGitDir(s.ctx)
	if err != nil {
		return true
	}
	for _, name := range []string{"HEAD", "index", filepath.Join("logs", "HEAD")} {
		if fi, err := os.Stat(filepath.Join(dir, name)); err == nil &&
			s.in.Now().Sub(fi.ModTime()) < s.in.Opts.MinAge {
			return true
		}
	}
	return false
}

// ignoredGuard lists the ignored paths that match no clean.disposable entry.
func (s *sweep) ignoredGuard(repo git.Repo) (reason, msg string, ign []IgnoredPath) {
	paths, err := repo.IgnoredPaths(s.ctx)
	if err != nil {
		return "git-refused", err.Error(), nil
	}
	match := disposableMatcher(s.in.Opts.Disposable)
	for _, p := range paths {
		if match(p) {
			continue
		}
		ip := IgnoredPath{Path: p}
		if !s.in.Opts.NoSizes {
			ip.Bytes, _ = pathSize(filepath.Join(repo.Dir, filepath.FromSlash(p)))
		}
		ign = append(ign, ip)
	}
	if len(ign) > 0 && !s.in.Opts.IncludeIgnored {
		return "ignored-files", fmt.Sprintf("%d ignored paths match no clean.disposable entry", len(ign)), ign
	}
	return "", "", ign
}

func pathSize(p string) (int64, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, err
	}
	if !fi.IsDir() {
		return fi.Size(), nil
	}
	n, _ := dirStats(p)
	return n, nil
}

// settleBranch decides the branch of a removed (or planned) worktree, or of a
// task branch with no worktree. Only a strong proof deletes it.
func (s *sweep) settleBranch(from Item, strong bool) {
	it := Item{Kind: KindBranch, Branch: from.Branch, Task: from.Task, Tip: from.Tip,
		Proof: from.Proof, Unlanded: from.Unlanded}
	if !strong {
		s.keep(it, "branch-unproven", "")
		return
	}
	if !s.apply {
		it.Action = ActionRemove
		s.add(it)
		return
	}
	s.hook(it)
	if on, err := s.checkedOut(it.Branch); on {
		msg := "checked out in a worktree"
		if err != nil {
			msg = err.Error()
		}
		s.keep(it, "checked-out", msg)
		return
	}
	err := s.main.DeleteBranchAt(s.ctx, it.Branch, it.Tip)
	switch {
	case err == nil:
		it.Action = ActionRemove
		s.add(it)
	case errors.Is(err, git.ErrRefMoved):
		s.keep(it, "moved", "the branch moved since listing")
	default:
		it.Action, it.Message = ActionFailed, err.Error()
		s.add(it)
	}
}

// branches handles task branches that no linked worktree has checked out.
func (s *sweep) branches() error {
	seen := map[string]bool{}
	for i := range s.in.Tasks {
		t := &s.in.Tasks[i]
		b := t.Branch
		if b == "" || seen[b] || (s.single && b != s.in.Opts.Branch) {
			continue
		}
		seen[b] = true
		tip, ok, err := s.main.ResolveRef(s.ctx, "refs/heads/"+b)
		if err != nil {
			return err
		}
		if !ok || s.linkedHas(b) {
			continue
		}
		it := Item{Kind: KindBranch, Branch: b, Task: t.Slug, Tip: tip}
		switch {
		case b == s.in.Default:
			s.keep(it, "default-branch", "")
			continue
		case s.wts[0].Branch == b:
			s.keep(it, "checked-out", "checked out in the main checkout")
			continue
		}
		v, err := s.prove(t, tip)
		if err != nil {
			return err
		}
		it.Proof, it.Unlanded = v.proof, v.unlanded
		switch {
		case v.reason != "":
			s.keep(it, v.reason, "")
		case s.kept(b):
			s.keep(it, "keep", "")
		case s.in.Opts.SHA != "" && s.in.Opts.SHA != tip:
			s.keep(it, "moved", "tip is not "+s.in.Opts.SHA)
		default:
			s.settleBranch(it, v.strong)
		}
	}
	return nil
}

// linkedHas reports whether a worktree other than the main checkout, even a
// prunable one, has the branch checked out.
func (s *sweep) linkedHas(branch string) bool {
	for i, w := range s.wts {
		if i > 0 && w.Branch == branch {
			return true
		}
	}
	return false
}

// prune handles the entries git calls prunable. `git worktree prune` is
// repo-wide, so it runs only when no entry is a stranger, kept or locked.
func (s *sweep) prune() {
	if s.single {
		return
	}
	var ents []git.Worktree
	for i, w := range s.wts {
		if i > 0 && w.Prunable {
			ents = append(ents, w)
		}
	}
	if len(ents) == 0 {
		return
	}
	var blockers []string
	for _, w := range ents {
		if w.Locked || s.kept(w.Branch) || s.taskFor(w.Branch) == nil {
			blockers = append(blockers, nameOf(w))
		}
	}
	for _, w := range ents {
		it := Item{Kind: KindPrunable, Path: w.Path, Branch: w.Branch}
		if t := s.taskFor(w.Branch); t != nil {
			it.Task = t.Slug
		}
		switch {
		case w.Locked:
			s.keep(it, "locked", w.LockedReason)
		case len(blockers) > 0:
			s.keep(it, "prune-blocked", "blocked by: "+strings.Join(blockers, ", "))
		default:
			it.Action = ActionRemove
			s.add(it)
		}
	}
	if len(blockers) > 0 || !s.apply {
		return
	}
	s.hook(Item{Kind: KindPrunable})
	if !s.pruneSetUnchanged(ents) {
		for i := range s.rep.Items {
			if it := &s.rep.Items[i]; it.Kind == KindPrunable && it.Action == ActionRemoved {
				it.Action, it.Reason = ActionKept, "prune-blocked"
				it.Message = "the prunable set changed since listing"
			}
		}
		return
	}
	if err := s.main.WorktreePrune(s.ctx); err != nil {
		for i := range s.rep.Items {
			if it := &s.rep.Items[i]; it.Kind == KindPrunable && it.Action == ActionRemoved {
				it.Action, it.Message = ActionFailed, err.Error()
			}
		}
	}
}

// pruneSetUnchanged re-lists and reports whether the prunable entries are
// exactly the ones that were planned.
func (s *sweep) pruneSetUnchanged(ents []git.Worktree) bool {
	now, err := listWorktrees(s.ctx, s.main)
	if err != nil {
		return false
	}
	want := map[string]bool{}
	for _, w := range ents {
		want[pathKey(w.Path)] = true
	}
	n := 0
	for i, w := range now {
		if i > 0 && w.Prunable {
			if !want[pathKey(w.Path)] {
				return false
			}
			n++
		}
	}
	return n == len(want)
}

func nameOf(w git.Worktree) string {
	if w.Branch != "" {
		return w.Branch
	}
	return w.Path
}
