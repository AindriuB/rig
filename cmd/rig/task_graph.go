package main

import (
	"context"
	"fmt"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/taskgraph"
	"github.com/AindriuB/rig/internal/workflow"
)

// taskGraph implements `rig task graph`: the dependency graph of the tasks'
// depends fields. Exit codes: 0 nothing missing and no cycle; 1 a missing
// dependency or a cycle (the graph is still printed); 2 usage or store error.
func (a *app) taskGraph(ctx context.Context, args []string) int {
	fs := newFlags()
	repo, format := fs.str("--repo"), fs.str("--format")
	all := fs.boolean("--all")
	const usage = "usage: rig task graph [--format text|mermaid|dot] [--all] [--repo <dir>]"
	if pos, err := fs.parse(args); err != nil || len(pos) > 0 {
		return a.fail("task graph", usage)
	}
	switch *format {
	case "", "text", "mermaid", "dot":
	default:
		return a.fail("task graph", usage)
	}
	w, err := a.openWork(ctx, *repo, true)
	if err != nil {
		return a.storeFail("task graph", err)
	}
	tasks, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return a.storeFail("task graph", err)
	}
	in := make([]taskgraph.Task, 0, len(tasks))
	for _, t := range tasks {
		v, err := w.view(ctx, t)
		if err != nil {
			return a.storeFail("task graph", err)
		}
		refs, err := taskgraph.RefsOf(v.Fields[workflow.DependsField])
		if err != nil {
			return a.fail("task graph", "task %s: field %s: %v", taskName(v.Slug, v.Short), workflow.DependsField, err)
		}
		ext := ""
		if t.External != nil {
			ext = t.External.Key
		}
		in = append(in, taskgraph.Task{ExternalKey: ext, ID: v.ID, Short: v.Short, Slug: v.Slug, State: v.State,
			Final: w.wf.States[v.State].Final, Refs: refs})
	}
	g := taskgraph.Build(in, *all)
	out := g.Text()
	switch *format {
	case "mermaid":
		out = g.Mermaid()
	case "dot":
		out = g.Dot()
	}
	_, _ = fmt.Fprint(a.stdout, out)
	if g.Problems() {
		return 1
	}
	return 0
}
