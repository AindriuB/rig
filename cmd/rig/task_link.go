package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/workflow"
)

// taskNewFrom is `rig task new --from`: a thin wrapper over intake, the
// function `rig tracker pull` uses too.
func (a *app) taskNewFrom(ctx context.Context, repo, from, state, slug string, rawFields []string, asJSON bool) int {
	const cmd = "task new"
	w, err := a.openWork(ctx, repo, true)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	fields, err := task.ParseFieldArgs(w.wf, rawFields, false)
	if err != nil {
		return a.fail(cmd, "%v", errcode.New(errcode.Usage, err))
	}
	// Before the tracker is read.
	startState, err := intakeState(w.wf, state)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	tr, spec, err := a.selectTracker(ctx, w.dir)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	kind, key, prefixed := task.SplitRef(from)
	if prefixed && kind != spec.Kind {
		return a.failUsage(cmd, "--from %q: the tracker is %s", from, spec.Kind)
	}
	if err := tracker.ValidateKey(key); err != nil {
		return a.failUsage(cmd, "--from %q: %v", from, err)
	}
	item, err := intake(ctx, a, w.st, tr, w.wf, key, intakeOpts{State: startState, Slug: slug, Fields: fields, Link: spec.Link})
	if err != nil {
		return a.storeFail(cmd, err)
	}
	// An issue already linked wrote nothing: a --once key that any task's
	// creating event carries is a repeat of an earlier run, the rule the
	// store applies in CreateTaskEvent, not an intake of an existing task.
	if item.Existing && w.once != "" {
		all, err := w.st.Tasks(ctx, store.TaskFilter{})
		if err != nil {
			return a.storeFail(cmd, err)
		}
		for _, t := range all {
			log, err := w.st.Events(ctx, t.ID)
			if err != nil {
				return a.storeFail(cmd, err)
			}
			if store.CreatedOnce(log, w.once) {
				return a.storeFail(cmd, store.ErrRepeat)
			}
		}
	}
	for _, warn := range item.Warnings {
		_, _ = fmt.Fprintf(a.stderr, "rig %s: warning: %s\n", cmd, warn)
	}
	// An issue already linked took no value.
	if !item.Existing {
		a.warnPaths(ctx, cmd, w, fieldValues(w.wf.Fields, rawFields), false)
	}
	return a.printTask(ctx, cmd, w, item.Task, asJSON)
}

// taskParent is `rig task parent <task> <parent|none>`. A cycle or a parent
// that does not exist is a refusal (exit 1) and nothing is written.
func (a *app) taskParent(ctx context.Context, args []string) int {
	const cmd = "task parent"
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, cmd, args)
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 2 {
		return a.fail(cmd, "usage: rig task parent <task> <parent|none> [--actor <name>] [--once <k>] [--json] [--repo <dir>]")
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail(cmd, err)
	}
	parent := ""
	if pos[1] != "none" {
		p, err := w.st.Task(ctx, pos[1])
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrAmbiguous) {
			return a.storeFail(cmd, &refusal{reason: fmt.Sprintf("parent: %v", err)})
		}
		if err != nil {
			return a.storeFail(cmd, err)
		}
		parent = p.ID
	}
	// An Update callback must not call the store, so the tasks the check
	// needs are read first. Two writers on two tasks are not atomic across
	// tasks; the window is the one `task link` has.
	tasks, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return a.storeFail(cmd, err)
	}
	ev, err := store.NewEvent(store.KindParent, store.ParentData{Task: parent})
	if err != nil {
		return a.storeFail(cmd, err)
	}
	after, err := w.st.Update(ctx, t.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		if cur.Parent == parent {
			return nil, nil
		}
		if err := store.CheckParent(cur.ID, parent, tasks); err != nil {
			return nil, &refusal{reason: err.Error()}
		}
		return []store.Event{ev}, nil
	})
	if err != nil {
		return a.storeFail(cmd, err)
	}
	return a.printTask(ctx, cmd, w, after, *asJSON)
}

// taskLink is `rig task link <task> <ref>`: it links an existing task to an
// issue, then does one refresh. The issue is read first, so a key the tracker
// does not know, or answers with another key, writes no link. The uniqueness check is the store's; two
// writers linking one issue from two tasks are not atomic across tasks, and
// the window is small.
func (a *app) taskLink(ctx context.Context, args []string) int {
	const cmd = "task link"
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, cmd, args)
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 2 {
		return a.fail(cmd, "usage: rig task link <task> [<kind>:]<key> [--actor <name>] [--once <k>] [--json] [--repo <dir>]")
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	kind, key, prefixed := task.SplitRef(pos[1])
	if err := tracker.ValidateKey(key); err != nil {
		return a.failUsage(cmd, "%q: %v", pos[1], err)
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail(cmd, err)
	}
	tr, spec, err := a.selectTracker(ctx, w.dir)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	if prefixed && kind != spec.Kind {
		return a.failUsage(cmd, "%q: the tracker is %s", pos[1], spec.Kind)
	}
	issue, err := tr.Issue(ctx, key)
	if errors.Is(err, tracker.ErrNotFound) {
		return a.fail(cmd, "%s was not found in the tracker", key)
	}
	if err != nil {
		return a.fail(cmd, "%s: %v", key, err)
	}
	if err := checkIssueKey("issue", issue.Key); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if !strings.EqualFold(issue.Key, key) {
		return a.fail(cmd, "the tracker answered %s for %s; link it as rig task link %s %s", issue.Key, key, t.Short, issue.Key)
	}
	data := store.ExternalData{
		Kind: spec.Link.Kind, Host: spec.Link.Host, Project: spec.Link.Project, Key: issue.Key,
		URL: issue.URL, Type: issue.Type, Owned: w.wf.OwnedFields(),
	}
	if p := issue.Parent; p != nil {
		if err := checkIssueKey("parent", p.Key); err != nil {
			return a.fail(cmd, "%v", err)
		}
		data.ParentKey = p.Key
	}
	// One write carries the link, the refresh and the parent, so the --once
	// key marks the whole result: a failure anywhere leaves nothing recorded
	// and a retry with the key starts over. The tasks the parent lookup needs
	// are read first, as the callback must not call the store.
	tasks, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return a.storeFail(cmd, err)
	}
	link := &store.External{Kind: data.Kind, Host: data.Host, Project: data.Project, Key: data.Key,
		URL: data.URL, Type: data.Type, Owned: data.Owned, ParentKey: data.ParentKey}
	var warns []string
	var lost []replacedField
	after, _, err := w.st.UpdateLog(ctx, t.ID, func(cur store.Task, _ []store.Finding, log []store.Event) ([]store.Event, error) {
		var evs []store.Event
		warns, lost = nil, []replacedField{}
		owned := data.Owned
		// Already linked to this very issue: no link event, only the refresh,
		// planned from the link's stored owned list.
		_, same := store.Linked(link, []store.Task{cur})
		if !same {
			ev, err := store.NewEvent(store.KindExternal, data)
			if err != nil {
				return nil, err
			}
			evs = append(evs, ev)
			cur.External = link
		} else if cur.External != nil {
			owned = cur.External.Owned
		}
		values := ownedValues(w.wf, issue, owned)
		plan, err := a.planRefresh(cur, issue, values)
		if err != nil {
			return nil, err
		}
		evs = append(evs, plan.events...)
		// A new link has no snapshot: every value of the task's own that the
		// issue's replaces is lost. A repeated link loses what a refresh does.
		if len(evs) > len(plan.events) {
			for _, name := range plan.changed {
				if v := currentValue(cur, name); !emptyValue(v) {
					lost = append(lost, replacedField{Field: name, Lost: v})
				}
			}
		} else {
			lost = append(lost, plan.replaced...)
		}
		// The issue's parent as it is now, not the link's stored key. A new
		// link forgets an earlier clear.
		if data.ParentKey != "" && cur.Parent == "" && (!same || !parentCleared(log)) {
			id, warn := parentFor(cur, data.ParentKey, tasks)
			if warn != "" {
				warns = append(warns, warn)
			}
			if id != "" {
				ev, err := store.NewEvent(store.KindParent, store.ParentData{Task: id})
				if err != nil {
					return nil, err
				}
				evs = append(evs, ev)
				// A planned sync already carries the parent.
				if len(plan.events) == 0 && !parentRecorded(cur.External, data.ParentKey) {
					sync, err := a.parentSync(cur.External, data.ParentKey)
					if err != nil {
						return nil, err
					}
					evs = append(evs, sync)
				}
			}
		}
		return evs, nil
	})
	if errors.Is(err, store.ErrLinked) {
		return a.storeFail(cmd, &refusal{reason: err.Error()})
	}
	if err != nil {
		return a.storeFail(cmd, err)
	}
	for _, warn := range warns {
		_, _ = fmt.Fprintf(a.stderr, "rig %s: warning: %s\n", cmd, warn)
	}
	for _, r := range lost {
		_, _ = fmt.Fprintf(a.stderr, "rig %s: replaced %s with the issue's; the task's log keeps the old value\n", cmd, r.Field)
	}
	if !*asJSON {
		return a.printTask(ctx, cmd, w, after, false)
	}
	v, err := w.view(ctx, after)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	return a.printJSON(linkOut{TaskView: v, Replaced: lost})
}

// linkOut is `rig task link --json`.
type linkOut struct {
	workflow.TaskView
	Replaced []replacedField `json:"replaced"`
}

// emptyValue reports whether a field holds nothing a link could lose.
func emptyValue(v any) bool {
	return sameValue(v, nil) || sameValue(v, "") || sameValue(v, []string{})
}

// listShape is the hierarchy flags of `rig task list`: at most one is given.
type listShape struct {
	parent      *string
	roots, tree *bool
}

func addListShape(fs *flagSet) listShape {
	return listShape{parent: fs.str("--parent"), roots: fs.boolean("--roots"), tree: fs.boolean("--tree")}
}

// parentGiven reports whether --parent is in args, even with an empty value.
func parentGiven(args []string) bool {
	return slices.ContainsFunc(args, func(s string) bool { return s == "--parent" || strings.HasPrefix(s, "--parent=") })
}

// count is how many of --parent, --roots and --tree were given.
func (s listShape) count(args []string) int {
	n := 0
	for _, on := range []bool{parentGiven(args), *s.roots, *s.tree} {
		if on {
			n++
		}
	}
	return n
}

func (s listShape) active(args []string) bool { return s.count(args) > 0 }

// shapeViews narrows and orders views, which are already filtered by state,
// as the hierarchy flag asks. With --tree the depths of the result are
// returned too; a view whose parent is not among views is a root.
func (a *app) shapeViews(ctx context.Context, w *work, s listShape, views []workflow.TaskView) ([]workflow.TaskView, []int, error) {
	out := []workflow.TaskView{}
	switch {
	case *s.roots:
		for _, v := range views {
			if v.Parent == "" {
				out = append(out, v)
			}
		}
	case *s.tree:
		out, depths := task.TreeViews(views)
		return out, depths, nil
	default:
		p, err := w.st.Task(ctx, *s.parent)
		if err != nil {
			return nil, nil, err
		}
		for _, v := range views {
			if v.Parent == p.ID {
				out = append(out, v)
			}
		}
	}
	return out, nil, nil
}

// treeLineMD is one task as a Markdown bullet, without its parent.
func treeLineMD(v workflow.TaskView) string {
	line := fmt.Sprintf("- %s [%s] %s (%s)", v.Short, mdLine(v.State), mdLine(v.Title), mdLine(v.Slug))
	if v.External != nil && v.External.Key != "" {
		line += " — " + mdLine(v.External.Key)
	}
	return line + "\n"
}

// renderTreeMD renders `rig task list --tree --markdown`: children indented
// under their parent instead of marked with "←".
func renderTreeMD(views []workflow.TaskView, depths []int) string {
	var b strings.Builder
	b.WriteString("# Tasks\n\n")
	for i, v := range views {
		b.WriteString(strings.Repeat("  ", depths[i]) + treeLineMD(v))
	}
	if len(views) == 0 {
		b.WriteString("none\n")
	}
	return b.String()
}

// showChildren is `rig task show --children --json`: the Task and its children.
type showChildren struct {
	workflow.TaskView
	Children []workflow.TaskView `json:"children"`
}

// childViews returns the tasks whose parent is t, in the store's order.
func (a *app) childViews(ctx context.Context, w *work, t store.Task) ([]workflow.TaskView, error) {
	tasks, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	out := []workflow.TaskView{}
	for _, c := range tasks {
		if c.Parent != t.ID {
			continue
		}
		v, err := w.view(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// renderChildrenMD is the "Children" section of `rig task show`.
func renderChildrenMD(kids []workflow.TaskView) string {
	var b strings.Builder
	b.WriteString("## Children\n\n")
	for _, v := range kids {
		b.WriteString(treeLineMD(v))
	}
	if len(kids) == 0 {
		b.WriteString("none\n")
	}
	return b.String()
}

// taskUnlink is `rig task unlink <task>`: it removes the link. The owned
// fields keep their last values and become the task's own.
func (a *app) taskUnlink(ctx context.Context, args []string) int {
	const cmd = "task unlink"
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, cmd, args)
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail(cmd, "usage: rig task unlink <task> [--actor <name>] [--once <k>] [--json] [--repo <dir>]")
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail(cmd, err)
	}
	ev, err := store.NewEvent(store.KindExternal, store.ExternalData{})
	if err != nil {
		return a.storeFail(cmd, err)
	}
	after, err := w.st.Update(ctx, t.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		if cur.External == nil {
			return nil, &refusal{reason: fmt.Sprintf("%s is not linked to an issue", cur.Short)}
		}
		return []store.Event{ev}, nil
	})
	if err != nil {
		return a.storeFail(cmd, err)
	}
	return a.printTask(ctx, cmd, w, after, *asJSON)
}

func treeViews(views []workflow.TaskView) ([]workflow.TaskView, []int) { return task.TreeViews(views) }
