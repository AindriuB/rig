package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
	"github.com/AindriuB/rig/internal/workflow"
)

// workflowArg loads the workflow a command reads: the file named, else the
// workflow in effect. A workflow that breaks the format's rules comes back
// with its *workflow.InvalidError, for the caller to decide.
func (a *app) workflowArg(ctx context.Context, repoFlag string, pos []string) (*workflow.Workflow, sourceView, *workflow.InvalidError, error) {
	var (
		wf   *workflow.Workflow
		src  workflow.Source
		sv   sourceView
		lerr error
	)
	if len(pos) == 1 {
		file := pos[0]
		if !filepath.IsAbs(file) {
			file = filepath.Join(a.cwd, file)
		}
		wf, src, lerr = workflow.Load(file)
		sv = sourceView{Path: src.Path}
	} else {
		dir, err := a.repoDir(repoFlag)
		if err != nil {
			return nil, sv, nil, err
		}
		wf, src, lerr = a.loadWorkflow(ctx, dir)
		sv = a.sourceView(src)
	}
	var invalid *workflow.InvalidError
	if lerr != nil && (wf == nil || !errors.As(lerr, &invalid)) {
		return nil, sv, nil, lerr
	}
	return wf, sv, invalid, nil
}

func (a *app) workflowExplain(ctx context.Context, args []string) int {
	fs := newFlags()
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil {
		return a.fail("workflow explain", "%v", err)
	}
	if len(pos) > 1 {
		return a.failUsage("workflow explain", "at most one file, got %d arguments", len(pos))
	}
	wf, sv, invalid, err := a.workflowArg(ctx, *repo, pos)
	if err != nil {
		return a.fail("workflow explain", "%v", err)
	}
	if invalid != nil {
		return a.fail("workflow explain", "%v", invalid)
	}
	ex := wf.Explain()
	if *asJSON {
		return a.printJSON(struct {
			Source sourceView `json:"source"`
			workflow.Explanation
		}{sv, ex})
	}
	out := a.stdout
	_, _ = fmt.Fprintf(out, "workflow %s, version %d (%s)\nA task starts in %s.\nstates:\n", ex.Name, ex.Version, sv, ex.Initial)
	for _, s := range ex.States {
		var bits []string
		if s.Initial {
			bits = append(bits, "initial")
		}
		if s.Final {
			bits = append(bits, "final")
		}
		if s.Drop {
			bits = append(bits, "drop")
		}
		bits = append(bits, "who "+s.Who)
		if s.Action != "" {
			bits = append(bits, "action "+s.Action)
		}
		if s.ShaBound {
			bits = append(bits, "sha-bound")
		}
		_, _ = fmt.Fprintf(out, "  %s: %s\n", s.Name, strings.Join(bits, ", "))
	}
	_, _ = fmt.Fprintln(out, "moves:")
	for _, m := range ex.Moves {
		_, _ = fmt.Fprintf(out, "  %s\n", m.Sentence)
	}
	if len(ex.Budgets) > 0 {
		_, _ = fmt.Fprintln(out, "budgets:")
		for _, b := range ex.Budgets {
			_, _ = fmt.Fprintf(out, "  %s\n", b.Sentence)
		}
	}
	if len(ex.Hooks) > 0 {
		_, _ = fmt.Fprintln(out, "hooks:")
		for _, h := range ex.Hooks {
			line := fmt.Sprintf("  %s: on %s, mode %s", h.Name, strings.Join(h.On, " "), h.Mode)
			if h.From != "" {
				line += ", from " + h.From
			}
			if h.When != "" {
				line += ", when " + h.When
			}
			_, _ = fmt.Fprintln(out, line)
		}
	}
	return 0
}

func (a *app) workflowTry(ctx context.Context, args []string) int {
	fs := newFlags()
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil {
		return a.fail("workflow try", "%v", err)
	}
	if len(pos) > 1 {
		return a.failUsage("workflow try", "at most one file, got %d arguments", len(pos))
	}
	wf, _, _, err := a.workflowArg(ctx, *repo, pos)
	if err != nil {
		return a.fail("workflow try", "%v", err)
	}
	// The scratch store lives in memory and is dropped; the repository's
	// store is never opened.
	rep, err := wf.Try(ctx, memstore.New(store.Options{}))
	if err != nil {
		return a.fail("workflow try", "%v", err)
	}
	code := 0
	if !rep.OK() {
		code = 1
	}
	if *asJSON {
		if rc := a.printJSON(rep); rc != 0 {
			return rc
		}
		return code
	}
	out := a.stdout
	for _, m := range rep.Moves {
		line := fmt.Sprintf("%s -> %s: %s", m.From, m.To, m.Status)
		if m.Why != "" {
			line += " (" + m.Why + ")"
		}
		if len(m.Assumed) > 0 {
			line += " [assumed gates: " + strings.Join(m.Assumed, ", ") + "]"
		}
		_, _ = fmt.Fprintln(out, line)
	}
	for _, s := range rep.Unreached {
		_, _ = fmt.Fprintf(out, "state %s: no move reaches it\n", s)
	}
	for _, s := range rep.DeadEnds {
		_, _ = fmt.Fprintf(out, "state %s: not final, and no move leaves it\n", s)
	}
	if code == 0 {
		_, _ = fmt.Fprintf(out, "workflow %s: every move can be taken\n", wf.Name)
	}
	return code
}

func (a *app) workflowDiff(ctx context.Context, args []string) int {
	fs := newFlags()
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil {
		return a.fail("workflow diff", "%v", err)
	}
	if len(pos) != 1 {
		return a.failUsage("workflow diff", "want one file, got %d arguments", len(pos))
	}
	next, _, invalid, err := a.workflowArg(ctx, "", pos)
	if err != nil {
		return a.fail("workflow diff", "%v", err)
	}
	if invalid != nil {
		return a.fail("workflow diff", "%v", invalid)
	}
	w, err := a.openWork(ctx, *repo, true)
	if err != nil {
		return a.storeFail("workflow diff", err)
	}
	all, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return a.fail("workflow diff", "%v", err)
	}
	var live []store.Task
	for _, t := range all {
		if !w.wf.States[t.State].Final {
			live = append(live, t)
		}
	}
	stranded := next.Strands(live)
	if stranded == nil {
		stranded = []workflow.Stranded{}
	}
	code := 0
	if len(stranded) > 0 {
		code = 1
	}
	if *asJSON {
		if rc := a.printJSON(struct {
			Stranded []workflow.Stranded `json:"stranded"`
		}{stranded}); rc != 0 {
			return rc
		}
		return code
	}
	for _, s := range stranded {
		name := s.Slug
		if name == "" {
			name = s.Short
		}
		_, _ = fmt.Fprintf(a.stdout, "%s (%s): %s\n", name, s.Short, s.Reason)
	}
	if code == 0 {
		_, _ = fmt.Fprintf(a.stdout, "no task is stranded by %s\n", next.Name)
	}
	return code
}
