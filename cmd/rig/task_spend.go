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
)

const spendUsage = "usage: rig task spend <task> <counter> --reason <text> [--claim <id>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]"

// taskSpend implements `rig task spend`. Exit 0: spent. Exit 1: refused
// (cap-reached, claim-held, claim-superseded), nothing written. Exit 2: usage
// or any other error.
func (a *app) taskSpend(ctx context.Context, args []string) int {
	const cmd = "task spend"
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, cmd, args)
	repo, reason, claimID := fs.str("--repo"), fs.str("--reason"), fs.str("--claim")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 2 || strings.TrimSpace(*reason) == "" {
		return a.fail(cmd, "%s", spendUsage)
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
	counter := pos[1]
	if !slices.Contains(w.wf.Counters, counter) {
		return a.failUsage(cmd, "%q is not a counter of workflow %s", counter, w.wf.Name)
	}
	after, err := task.SpendTask(ctx, w.st, w.wf, t.ID, task.SpendRequest{Counter: counter, Reason: *reason, Claim: *claimID})
	if err != nil {
		return a.spendFail(cmd, t.Slug, err)
	}
	spent := after.Counters[counter]
	var capOut, leftOut *int
	if c, ok := w.wf.Budget(counter); ok {
		left := max(c-spent, 0)
		capOut, leftOut = &c, &left
	}
	if *asJSON {
		return a.printJSON(struct {
			Task    string `json:"task"`
			Counter string `json:"counter"`
			Spent   int    `json:"spent"`
			Cap     *int   `json:"cap"`
			Left    *int   `json:"left"`
		}{after.Short, counter, spent, capOut, leftOut})
	}
	line := fmt.Sprintf("%s  %s  %d", taskName(after.Slug, after.Short), counter, spent)
	if capOut != nil {
		line += fmt.Sprintf(" of %d", *capOut)
	}
	_, _ = fmt.Fprintln(a.stdout, line)
	return 0
}

// spendFail reports a failed spend or budgeted count: a refusal is exit 1
// with its code, anything else goes to storeFail.
func (a *app) spendFail(cmd, slug string, err error) int {
	var r *task.ClaimRefusedError
	if errors.As(err, &r) {
		return a.claimRefused(cmd, slug, r.Code, r.Msg, nil)
	}
	if code, ok := errcode.Of(err); ok && code == errcode.CapReached {
		return a.claimRefused(cmd, slug, code, err.Error(), nil)
	}
	switch {
	case errors.Is(err, store.ErrClaimSuperseded):
		return a.claimRefused(cmd, slug, errcode.ClaimSuperseded, err.Error(), nil)
	case errors.Is(err, store.ErrClaimHeld):
		return a.claimRefused(cmd, slug, errcode.ClaimHeld, err.Error(), nil)
	}
	return a.storeFail(cmd, err)
}
