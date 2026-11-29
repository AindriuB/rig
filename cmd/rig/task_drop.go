package main

import (
	"context"
	"fmt"

	"github.com/AindriuB/rig/internal/workflow"
)

const taskDropUsage = "usage: rig task drop <task> --reason <text> [--actor <name>] [--once <k>] [--json] [--repo <dir>]"

// taskDrop is `task move <task> <drop-state> --reason <text>`, where the drop
// state is the workflow's final state marked "drop": true.
func (a *app) taskDrop(ctx context.Context, args []string) int {
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "task drop", args)
	repo, reason := fs.str("--repo"), fs.str("--reason")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 || *reason == "" {
		return a.fail("task drop", "%s", taskDropUsage)
	}
	if err := actorOK(); err != nil {
		return a.fail("task drop", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("task drop", "%v", err)
	}
	w, err := a.openWork(ctx, *repo, true)
	if err != nil {
		return a.storeFail("task drop", err)
	}
	var drop string
	for _, n := range sortedKeys(w.wf.States) {
		if w.wf.States[n].Drop {
			drop = n
			break
		}
	}
	if drop == "" {
		return a.refuse("task drop", `the workflow has no drop state; mark a final state with "drop": true`)
	}
	res, err := w.move(ctx, pos[0], drop, workflow.Args{Reason: *reason})
	if err != nil {
		return a.storeFail("task drop", err)
	}
	hookErrs := []string{}
	for _, he := range res.hookErrors {
		hookErrs = append(hookErrs, he.Error())
	}
	if *asJSON {
		return a.printJSON(moveOut{res.view, hookErrs})
	}
	_, _ = fmt.Fprintf(a.stdout, "%s  %s\n", res.view.Short, res.view.State)
	return 0
}
