package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/gitref"
	"github.com/AindriuB/rig/internal/task"
	"github.com/AindriuB/rig/internal/workflow"
)

// work is what a store command works with: the repository, its task store
// and the workflow in effect.
type work struct {
	dir  string
	repo git.Repo
	st   store.Store
	wf   *workflow.Workflow
	src  workflow.Source
	// once is this run's --once key; see checkOnce.
	once string
	// hooks is st's hook wrapper, nil when the store runs no hooks.
	hooks *hookWriter
}

// loadWorkflow returns the workflow in effect for the repository at dir:
// $RIG_WORKFLOW if set, else the config key "workflow" (read from the global
// file only, as the config package enforces), else "basic". A workflow that
// parses but breaks the format's rules comes back with an
// *workflow.InvalidError.
func (a *app) loadWorkflow(ctx context.Context, dir string) (*workflow.Workflow, workflow.Source, error) {
	name := strings.TrimSpace(a.getenv("RIG_WORKFLOW"))
	if name == "" {
		remote, err := git.Repo{Dir: dir}.RemoteURL(ctx, "origin")
		if err != nil {
			remote = ""
		}
		l, err := config.Open(config.Options{Remote: remote})
		if err != nil {
			return nil, workflow.Source{}, fmt.Errorf("read config: %w", err)
		}
		if v, ok := l.Get(config.KeyWorkflow); ok {
			name, _ = v.Value.(string)
		}
		if name == "" {
			name = config.DefaultWorkflow
		}
	}
	return workflow.Load(name)
}

// openWork opens the store and workflow for --repo (or the cwd). With
// needValid, a workflow that breaks the format's rules is an error listing
// its problems. Without it, such a workflow is returned in the work together
// with its *workflow.InvalidError, for commands that report on it; any other
// error returns no work.
func (a *app) openWork(ctx context.Context, repoFlag string, needValid bool) (*work, error) {
	return a.openWorkHooks(ctx, repoFlag, needValid, true)
}

// openWorkPlain is openWork with an unwrapped store: its writes run no hooks.
// rig tracker commands use it (spec D1: bulk commands run none).
func (a *app) openWorkPlain(ctx context.Context, repoFlag string, needValid bool) (*work, error) {
	return a.openWorkHooks(ctx, repoFlag, needValid, false)
}

func (a *app) openWorkHooks(ctx context.Context, repoFlag string, needValid, hooks bool) (*work, error) {
	dir, err := a.repoDir(repoFlag)
	if err != nil {
		return nil, err
	}
	wf, src, wfErr := a.loadWorkflow(ctx, dir)
	var invalid *workflow.InvalidError
	if wfErr != nil && (needValid || wf == nil || !errors.As(wfErr, &invalid)) {
		return nil, wfErr
	}
	open := a.store
	if open == nil {
		open = a.openStore
	}
	st, err := open(ctx, dir)
	if err != nil {
		return nil, err
	}
	w := &work{dir: dir, repo: git.Repo{Dir: dir}, st: st, wf: wf, src: src, once: a.onceKey}
	if hooks && wfErr == nil {
		w.hooks = &hookWriter{Store: st, w: w, a: a}
		w.st = w.hooks
	}
	return w, wfErr
}

// branch is the task's branch: its own, or else the workflow's template.
func (w *work) branch(t store.Task) string {
	if t.Branch != "" {
		return t.Branch
	}
	return w.wf.BranchFor(t)
}

// head returns the tip of the task's branch, or "" when the branch does not
// exist.
func (w *work) head(ctx context.Context, t store.Task) (string, error) {
	b := w.branch(t)
	if b == "" {
		return "", nil
	}
	oid, ok, err := w.repo.ResolveRef(ctx, "refs/heads/"+b)
	if err != nil {
		return "", fmt.Errorf("branch head of %s: %w", t.Short, err)
	}
	if !ok {
		return "", nil
	}
	return oid, nil
}

// view returns the task as rig shows it, with its branch head now.
func (w *work) view(ctx context.Context, t store.Task) (workflow.TaskView, error) {
	head, err := w.head(ctx, t)
	if err != nil {
		return workflow.TaskView{}, err
	}
	return w.wf.View(t, head), nil
}

// env is what gates need: branch heads, other tasks and a runner for command
// gates, which run in the repository's directory.
func (w *work) env() workflow.Env {
	return workflow.Env{
		HeadSha: w.head,
		Task:    w.st.Task,
		Runner:  workflow.ProcRunner{Dir: w.dir},
	}
}

// refusal is a move the workflow or a gate refused; nothing was written.
type refusal struct {
	reason string
	gates  []workflow.GateResult
	// code is why it was refused; empty is errcode.Other. task is its slug.
	code errcode.Code
	task string
}

func (r *refusal) Error() string { return r.reason }

// errMoved reports a task that changed between the gate check and the write.
var errMoved = errors.New("the task changed since it was read")

// moveRetries is how many times move re-reads and re-checks a task that
// changed under it before giving up with gitref.ErrConflict.
const moveRetries = 3

// moveResult is what a move did.
type moveResult struct {
	view       workflow.TaskView
	gates      []workflow.GateResult
	hookErrors []error
	// warnings say what of the arguments was not recorded as meant.
	warnings []string
}

// move takes the task ref names to the state to through one transition, its
// gates checked outside the store write. A refused move is a *refusal and
// writes nothing. Hooks run after the write; their failures are returned in
// the result, and the transition stands.
func (w *work) move(ctx context.Context, ref, to string, args workflow.Args) (moveResult, error) {
	for try := 0; ; try++ {
		res, err := w.moveOnce(ctx, ref, to, args)
		if !errors.Is(err, errMoved) {
			return res, err
		}
		if try == moveRetries {
			return moveResult{}, fmt.Errorf("move %s to %s: %w", ref, to, gitref.ErrConflict)
		}
	}
}

// moveOnce is one attempt at move; it returns errMoved when the task changed
// between reading it and writing.
func (w *work) moveOnce(ctx context.Context, ref, to string, args workflow.Args) (moveResult, error) {
	t, err := w.st.Task(ctx, ref)
	if err != nil {
		return moveResult{}, err
	}
	if err := w.checkOnce(ctx, t.ID); err != nil {
		return moveResult{}, err
	}
	findings, err := w.st.Findings(ctx, t.ID)
	if err != nil {
		return moveResult{}, err
	}
	head, err := w.head(ctx, t)
	if err != nil {
		return moveResult{}, err
	}
	from := w.wf.Effective(t, head)
	snap, err := snapshot(t, findings)
	if err != nil {
		return moveResult{}, err
	}

	if to == workflow.Previous {
		if t.Previous == "" {
			return moveResult{}, &refusal{reason: fmt.Sprintf("%s has no previous state", t.Short), code: errcode.NoTransition, task: t.Slug}
		}
		to = t.Previous
	}
	tr, found := pickTransition(w.wf.Transitions(from), to, t.Previous)
	if !found {
		return moveResult{}, &refusal{reason: fmt.Sprintf("no transition from %s to %s", from, to), code: errcode.NoTransition, task: t.Slug}
	}

	// The gates and the record both take the full id.
	var warnings []string
	if tr.Takes == workflow.TakesSha && args.Sha != "" && !task.FullCommitID(args.Sha) {
		if full, warning, ok := w.fullCommit(ctx, t, args.Sha); ok {
			args.Sha = full
			if warning != "" {
				warnings = append(warnings, warning)
			}
		} else {
			warnings = append(warnings, fmt.Sprintf("--sha %q is not a full commit id; recorded as given", args.Sha))
		}
	}
	for _, u := range []struct {
		flag, takes string
		given       bool
	}{
		{"--sha", workflow.TakesSha, args.Sha != ""},
		{"--pr", workflow.TakesPR, args.PR != 0},
		{"--reason", workflow.TakesReason, args.Reason != ""},
	} {
		if u.given && tr.Takes != u.takes {
			warnings = append(warnings, fmt.Sprintf("%s is not recorded: the move from %s to %s does not take it", u.flag, from, to))
		}
	}

	env, deps := w.recordingEnv()
	gates := w.wf.Check(ctx, env, t, findings, tr, args)
	for _, g := range gates {
		if !g.OK {
			code := errcode.GateRefused
			if len(w.wf.Validate()) > 0 {
				code = errcode.WorkflowInvalid
			}
			return moveResult{}, &refusal{reason: fmt.Sprintf("%s → %s refused by its gates", from, to), gates: gates, code: code, task: t.Slug}
		}
	}

	// A dependsIn gate read other tasks and their branch heads. Read them
	// again now, outside the Update callback (a store callback must not call
	// the store), and start over if any differs from what the gates used.
	// A dependency can still change between this re-read and the write, as
	// the branch head can between its check in the callback and the write;
	// that window is not closed.
	if err := w.recheckDeps(ctx, deps); err != nil {
		return moveResult{}, err
	}

	after, err := w.st.Update(ctx, t.ID, func(cur store.Task, curFindings []store.Finding) ([]store.Event, error) {
		// The gates passed on what was read above; anything that changed
		// since, the task, its findings or its branch head, means they must
		// be checked again.
		now, err := snapshot(cur, curFindings)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(now, snap) {
			return nil, errMoved
		}
		curHead, err := w.head(ctx, cur)
		if err != nil {
			return nil, err
		}
		if curHead != head {
			return nil, errMoved
		}
		return w.wf.Events(cur, head, tr, to, args)
	})
	if err != nil {
		return moveResult{}, err
	}

	var hookErrs []error
	if w.hooks != nil {
		hookErrs = w.hooks.take()
	}
	return moveResult{view: w.wf.View(after, head), gates: gates, hookErrors: hookErrs, warnings: warnings}, nil
}

// fullCommit returns the full id of the one commit that text abbreviates, or
// spells in another case. git resolves text as typed, so a ref of that name
// wins. When git finds no commit, the one id recorded on t that fits is meant.
// HEAD and branch names are not resolved: they name the caller's checkout.
// warning is set when a recorded id was taken for a text that other commits
// may fit too.
func (w *work) fullCommit(ctx context.Context, t store.Task, text string) (full, warning string, ok bool) {
	prefix := strings.ToLower(text)
	// 4 is the shortest abbreviation git resolves.
	if len(prefix) < 4 || strings.Trim(prefix, "0123456789abcdef") != "" {
		return "", "", false
	}
	oid, resolved, err := w.repo.CommitOf(ctx, text)
	if err != nil {
		return "", "", false
	}
	if !resolved {
		for _, sha := range t.Shas {
			if !task.FullCommitID(sha) || !strings.HasPrefix(sha, prefix) || sha == oid {
				continue
			}
			if oid != "" {
				return "", "", false
			}
			oid = sha
		}
	}
	// 40 characters are a full SHA-1 id, never an abbreviation. The prefix
	// check rejects a ref whose name looks like an id.
	if oid == "" || len(prefix) == 40 && len(oid) != 40 || !strings.HasPrefix(oid, prefix) {
		return "", "", false
	}
	if !resolved {
		warning = w.ambiguity(ctx, text, oid)
	}
	return oid, warning, true
}

// commitsWithPrefix is a variable so that a test can make the check fail.
var commitsWithPrefix = git.Repo.CommitsWithPrefix

// ambiguity is the warning for recording id for text, or "" when no other
// commit of the repository fits.
func (w *work) ambiguity(ctx context.Context, text, id string) string {
	const chose = "recorded as %s, the one already recorded on the task"
	commits, err := commitsWithPrefix(w.repo, ctx, text)
	if err != nil {
		return fmt.Sprintf("--sha %q may fit more than one commit (%v); "+chose, text, err, id)
	}
	if slices.ContainsFunc(commits, func(c string) bool { return c != id }) {
		return fmt.Sprintf("--sha %q fits more than one commit; "+chose, text, id)
	}
	return ""
}

// releaseOnRefusal releases claim id after move refused ref's move to `to`.
// Only a refusal releases; any other error leaves the claim. A claim that is
// no longer current is left alone.
func (a *app) releaseOnRefusal(ctx context.Context, repoFlag, ref, to, id string, moveErr error) {
	var r *refusal
	if !errors.As(moveErr, &r) {
		return
	}
	// The release is its own write: the move's --once key must not stamp it.
	key := a.onceKey
	a.onceKey = ""
	defer func() { a.onceKey = key }()
	w, err := a.openWork(ctx, repoFlag, false)
	if err != nil {
		_, _ = fmt.Fprintf(a.stderr, "rig task move: releasing claim %s: %v\n", id, err)
		return
	}
	_, _, err = task.ClaimTask(ctx, w.st, ref, task.ClaimRequest{
		Op: task.OpRelease, ID: id, Reason: fmt.Sprintf("move to %s refused: %s", to, r.reason),
	})
	var cr *task.ClaimRefusedError
	if err != nil && !errors.As(err, &cr) {
		_, _ = fmt.Fprintf(a.stderr, "rig task move: releasing claim %s: %v\n", id, err)
	}
}

// depReads is what the gates of one move read of other tasks: each task's
// JSON as returned for a reference, and each branch head by task ID.
type depReads struct {
	tasks map[string][]byte
	heads map[string]string
	// changed is set when two reads of the same task or head during one
	// Check disagree: no single state satisfied every gate.
	changed bool
}

// recordingEnv is env, noting every other task and branch head the gates read.
func (w *work) recordingEnv() (workflow.Env, *depReads) {
	reads := &depReads{tasks: map[string][]byte{}, heads: map[string]string{}}
	env := w.env()
	task, head := env.Task, env.HeadSha
	env.Task = func(ctx context.Context, ref string) (store.Task, error) {
		t, err := task(ctx, ref)
		if err == nil {
			b, merr := json.Marshal(t)
			if merr != nil {
				return store.Task{}, fmt.Errorf("snapshot of %s: %w", ref, merr)
			}
			if was, ok := reads.tasks[ref]; ok && !bytes.Equal(was, b) {
				reads.changed = true
			}
			reads.tasks[ref] = b
		}
		return t, err
	}
	env.HeadSha = func(ctx context.Context, t store.Task) (string, error) {
		h, err := head(ctx, t)
		if err == nil {
			if was, ok := reads.heads[t.ID]; ok && was != h {
				reads.changed = true
			}
			reads.heads[t.ID] = h
		}
		return h, err
	}
	return env, reads
}

// recheckDeps reads again what reads recorded and returns errMoved if any of
// it changed.
func (w *work) recheckDeps(ctx context.Context, reads *depReads) error {
	if reads.changed {
		return errMoved
	}
	for ref, was := range reads.tasks {
		cur, err := w.st.Task(ctx, ref)
		if err != nil {
			return err
		}
		b, err := json.Marshal(cur)
		if err != nil {
			return fmt.Errorf("snapshot of %s: %w", ref, err)
		}
		if !bytes.Equal(b, was) {
			return errMoved
		}
		if h, ok := reads.heads[cur.ID]; ok {
			now, err := w.head(ctx, cur)
			if err != nil {
				return err
			}
			if now != h {
				return errMoved
			}
		}
	}
	return nil
}

// pickTransition returns the transition among candidates that goes to to: an
// explicit one first, so its gates apply, else one to $previous when the
// task's previous state is to.
func pickTransition(candidates []workflow.Transition, to, previous string) (workflow.Transition, bool) {
	for _, c := range candidates {
		if c.To == to {
			return c, true
		}
	}
	for _, c := range candidates {
		if c.To == workflow.Previous && previous != "" && previous == to {
			return c, true
		}
	}
	return workflow.Transition{}, false
}

// snapshot encodes a task and its findings, to tell whether either changed
// between the gate check and the write.
func snapshot(t store.Task, findings []store.Finding) ([]byte, error) {
	if len(findings) == 0 {
		findings = nil
	}
	b, err := json.Marshal(struct {
		Task     store.Task      `json:"task"`
		Findings []store.Finding `json:"findings"`
	}{t, findings})
	if err != nil {
		return nil, fmt.Errorf("snapshot of %s: %w", t.Short, err)
	}
	return b, nil
}

// storeFail reports err from a store command and returns its exit code: 1
// for a refusal, printed with its failing gates; 2 for anything else (no
// such task, an ambiguous reference with its matches, a write conflict, an
// invalid workflow, a store or git error).
func (a *app) storeFail(cmd string, err error) int {
	if errors.Is(err, store.ErrRepeat) && a.onceKey != "" {
		return a.printRepeat()
	}
	var r *refusal
	if errors.As(err, &r) {
		_, _ = fmt.Fprintf(a.stderr, "rig %s: %s\n", cmd, r.reason)
		for _, g := range r.gates {
			if !g.OK {
				_, _ = fmt.Fprintf(a.stderr, "  %s: %s\n", g.Gate, g.Message)
			}
		}
		code := r.code
		if code == "" {
			code = errcode.Other
		}
		a.printErrorDoc(errBody{Code: code, Message: r.reason, Task: r.task, Gates: r.gates})
		return 1
	}
	return a.fail(cmd, "%v", err)
}
