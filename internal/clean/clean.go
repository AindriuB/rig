// Package clean is the engine behind `rig clean`: one sweep of one repository
// that lists stale task worktrees, task branches, prunable entries and build
// folders with the proof and reason for each, and with Apply removes only what
// passes every guard. It returns a report and prints nothing.
package clean

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/landed"
)

// ErrNoDefault reports that the default branch is unknown.
var ErrNoDefault = errors.New("clean: default branch is unknown")

// Item kinds, actions and proofs.
const (
	KindWorktree = "worktree"
	KindBranch   = "branch"
	KindPrunable = "prunable"
	KindBuildDir = "buildDir"

	ActionRemove  = "remove"
	ActionKeep    = "keep"
	ActionRemoved = "removed"
	ActionKept    = "kept"
	ActionFailed  = "failed"

	ProofDropped  = "dropped"
	ProofRecorded = "recorded"
)

// Task is what the engine needs of a store task.
type Task struct {
	Slug      string
	Branch    string
	State     string
	MergedSHA string // Shas["merged"]
	PR        int
}

// Options are the flags of `rig clean`.
type Options struct {
	Apply          bool
	Online         bool
	Fetch          bool
	Dropped        bool
	IncludeIgnored bool
	NoOpenFiles    bool
	NoSizes        bool
	MinAge         time.Duration
	Keep           []string
	// Branch and SHA select the single-target form.
	Branch, SHA string
	// Disposable and BuildDirs are the global clean.* lists.
	Disposable []string
	BuildDirs  []string
}

// Input is one sweep.
type Input struct {
	Repo    git.Repo // any directory of the repository
	Current string   // where rig was run from
	Default string
	Tasks   []Task
	// IsMerged and IsDropped say which task states are the merged and drop states.
	IsMerged, IsDropped func(state string) bool
	Forge               forge.Forge // nil: offline
	Opts                Options

	// Test seams. Lsof returns `lsof -n -P -F n` output; Now is the clock; Hook
	// runs between listing and each removal.
	Lsof func(ctx context.Context) ([]byte, error)
	Now  func() time.Time
	Hook func(Item)
}

// IgnoredPath is an ignored file or folder inside a worktree.
type IgnoredPath struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes,omitempty"`
}

// Item is one line of the report.
type Item struct {
	Kind     string        `json:"kind"`
	Path     string        `json:"path,omitempty"`
	Branch   string        `json:"branch,omitempty"`
	Task     string        `json:"task,omitempty"`
	Tip      string        `json:"tip,omitempty"`
	Proof    string        `json:"proof,omitempty"`
	Action   string        `json:"action"`
	Reason   string        `json:"reason,omitempty"`
	Message  string        `json:"message,omitempty"`
	Bytes    int64         `json:"bytes,omitempty"`
	Ignored  []IgnoredPath `json:"ignored,omitempty"`
	Unlanded *int          `json:"unlanded,omitempty"`
}

// Checks says how the open-files guard ran.
type Checks struct {
	OpenFiles string `json:"openFiles"` // "lsof", "skipped" or "unavailable"
}

// Report is the result of a sweep; its JSON form is the spec's output document.
type Report struct {
	Repo       string `json:"repo"`
	Default    string `json:"default"`
	Applied    bool   `json:"applied"`
	Checks     Checks `json:"checks"`
	Items      []Item `json:"items"`
	FreedBytes int64  `json:"freedBytes"`

	// Failed is true when an item failed. TargetKept is true in a
	// single-target run whose target, or part of it, was kept.
	Failed     bool `json:"-"`
	TargetKept bool `json:"-"`
}

type sweep struct {
	ctx     context.Context
	in      Input
	rep     *Report
	wts     []git.Worktree
	main    git.Repo
	apply   bool
	single  bool
	removed map[string]bool // real paths of worktrees removed in this sweep

	realCurrent string
	openLoaded  bool
	openUnknown bool
	openPaths   []string
}

// Run sweeps the repository. A forge failure under Online is an error; under
// Apply earlier items may already be removed, so the report so far comes back
// with the error.
func Run(ctx context.Context, in Input) (*Report, error) {
	if in.Default == "" {
		return nil, ErrNoDefault
	}
	if in.Now == nil {
		in.Now = time.Now
	}
	if in.Lsof == nil {
		in.Lsof = runLsof
	}
	if in.IsMerged == nil {
		in.IsMerged = func(string) bool { return false }
	}
	if in.IsDropped == nil {
		in.IsDropped = func(string) bool { return false }
	}
	if in.Opts.Fetch {
		if err := in.Repo.FetchPrune(ctx, "origin"); err != nil {
			return nil, err
		}
	}
	wts, err := listWorktrees(ctx, in.Repo)
	if err != nil {
		return nil, err
	}
	if len(wts) == 0 {
		return nil, errors.New("clean: git lists no worktrees")
	}
	s := &sweep{
		ctx: ctx, in: in, wts: wts, main: git.Repo{Dir: wts[0].Path},
		apply: in.Opts.Apply, single: in.Opts.Branch != "", removed: map[string]bool{},
		realCurrent: realPath(in.Current),
	}
	s.rep = &Report{Repo: wts[0].Path, Default: in.Default, Applied: s.apply, Items: []Item{}}
	s.rep.Checks.OpenFiles = "lsof"
	if in.Opts.NoOpenFiles {
		s.rep.Checks.OpenFiles = "skipped"
	}
	if err := s.worktrees(); err != nil {
		s.finish()
		return s.rep, err
	}
	if err := s.branches(); err != nil {
		s.finish()
		return s.rep, err
	}
	s.prune()
	if !s.single {
		s.buildDirs()
	}
	s.finish()
	return s.rep, nil
}

func (s *sweep) finish() {
	var freed int64
	for _, it := range s.rep.Items {
		if it.Action == ActionFailed {
			s.rep.Failed = true
		}
		if (it.Action == ActionRemove || it.Action == ActionRemoved) &&
			(it.Kind == KindWorktree || it.Kind == KindBuildDir) {
			freed += it.Bytes
		}
	}
	s.rep.FreedBytes = freed
	if s.single {
		s.rep.TargetKept = len(s.rep.Items) == 0
		for _, it := range s.rep.Items {
			if it.Action == ActionKeep || it.Action == ActionKept || it.Action == ActionFailed {
				s.rep.TargetKept = true
			}
		}
	}
}

// add records an item; under apply a planned action becomes its past tense.
func (s *sweep) add(it Item) {
	if s.apply {
		switch it.Action {
		case ActionRemove:
			it.Action = ActionRemoved
		case ActionKeep:
			it.Action = ActionKept
		}
	}
	s.rep.Items = append(s.rep.Items, it)
}

func (s *sweep) keep(it Item, reason, msg string) {
	it.Action, it.Reason, it.Message = ActionKeep, reason, msg
	s.add(it)
}

func (s *sweep) hook(it Item) {
	if s.in.Hook != nil {
		s.in.Hook(it)
	}
}

func (s *sweep) taskFor(branch string) *Task {
	for i := range s.in.Tasks {
		if s.in.Tasks[i].Branch != "" && s.in.Tasks[i].Branch == branch {
			return &s.in.Tasks[i]
		}
	}
	return nil
}

func (s *sweep) kept(branch string) bool {
	for _, k := range s.in.Opts.Keep {
		if k == branch {
			return true
		}
	}
	return false
}

// verdict is the landing proof of one tip.
type verdict struct {
	proof    string
	strong   bool // allows deleting the branch
	reason   string
	unlanded *int
}

func (s *sweep) prove(t *Task, tip string) (verdict, error) {
	switch {
	case s.in.IsDropped(t.State):
		if !s.in.Opts.Dropped {
			return verdict{reason: "dropped"}, nil
		}
		return verdict{proof: ProofDropped, strong: true, unlanded: s.unlanded(tip)}, nil
	case s.in.IsMerged(t.State):
		in := landed.Input{DefaultBranch: s.in.Default, Branch: t.Branch, Tip: tip, PR: t.PR}
		if s.in.Opts.Online {
			in.Forge = s.in.Forge
		}
		res, err := landed.Check(s.ctx, s.main, in)
		if err != nil {
			return verdict{}, err
		}
		if res.Landed {
			return verdict{proof: res.Proof, strong: true}, nil
		}
		if tip != "" && t.MergedSHA == tip {
			return verdict{proof: ProofRecorded}, nil
		}
		return verdict{reason: "unproven"}, nil
	}
	return verdict{reason: "task-open"}, nil
}

func (s *sweep) unlanded(tip string) *int {
	for _, ref := range []string{"refs/remotes/origin/" + s.in.Default, "refs/heads/" + s.in.Default} {
		if _, ok, err := s.main.ResolveRef(s.ctx, ref); err != nil || !ok {
			continue
		}
		if n, err := s.main.UnlandedCount(s.ctx, tip, ref); err == nil {
			return &n
		}
	}
	return nil
}

// checkedOut reports whether any registered worktree has branch checked out,
// read fresh because DeleteBranchAt does not look.
func (s *sweep) checkedOut(branch string) (bool, error) {
	wts, err := listWorktrees(s.ctx, s.main)
	if err != nil {
		return true, err
	}
	for _, w := range wts {
		if w.Branch == branch {
			return true, nil
		}
	}
	return false, nil
}

func realPath(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return normPath(r)
	}
	return normPath(p)
}

// normPath turns git's forward-slash paths into the platform form.
func normPath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(filepath.FromSlash(p))
}

// pathKey is the form two paths are compared in: normalised, and lower-cased
// on Windows, where the file system ignores case.
func pathKey(p string) string {
	p = normPath(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// listWorktrees lists the worktrees with every path normalised on entry.
func listWorktrees(ctx context.Context, r git.Repo) ([]git.Worktree, error) {
	wts, err := r.Worktrees(ctx)
	for i := range wts {
		wts[i].Path = normPath(wts[i].Path)
	}
	return wts, err
}

// within reports whether p is root or below it.
func within(p, root string) bool {
	p, root = pathKey(p), pathKey(root)
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

// dirStats walks root without following symlinks.
func dirStats(root string) (size int64, newest time.Time) {
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // unreadable entries are skipped
		}
		info, err := d.Info()
		if err != nil {
			return nil //nolint:nilerr // vanished entries are skipped
		}
		if !d.IsDir() {
			size += info.Size()
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return size, newest
}
