package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/AindriuB/rig/internal/landed"
	"github.com/AindriuB/rig/internal/task"
)

const taskLandedUsage = "usage: rig task landed <task> [--sha <sha>] [--online] [--repo <dir>] [--json]"

// landedOut is what `rig task landed --json` prints. Error is set only when
// the command could not answer (exit 2).
type landedOut struct {
	Slug   string `json:"slug"`
	SHA    string `json:"sha"`
	Landed bool   `json:"landed"`
	Proof  string `json:"proof"`
	Error  string `json:"error,omitempty"`
}

// taskLanded implements `rig task landed`: did the task's commit reach the
// default branch?
//
// Exit 0: landed. Exit 1: not landed. Exit 2: usage, or an error (an unknown
// default branch, an unreachable forge under --online).
func (a *app) taskLanded(ctx context.Context, args []string) int {
	const cmd = "task landed"
	fs := newFlags()
	repoFlag, shaFlag := fs.str("--repo"), fs.str("--sha")
	online, asJSON := fs.boolean("--online"), fs.boolean("--json")
	pos, err := fs.parse(args)
	// A parse error stops before a later --json is seen, so look at args.
	jsonOut := *asJSON || slices.Contains(args, "--json")
	out := landedOut{}
	if len(pos) == 1 {
		out.Slug = pos[0]
	}
	fail := func(format string, v ...any) int {
		out.Error = fmt.Sprintf(format, v...)
		if jsonOut {
			a.printJSON(out)
		}
		return a.fail(cmd, "%s", out.Error)
	}
	if err != nil || len(pos) != 1 {
		msg := taskLandedUsage
		if err != nil {
			msg = err.Error()
		}
		return fail("%s", msg)
	}
	if *shaFlag != "" && !task.FullCommitID(*shaFlag) {
		return fail("--sha must be the full commit id (40 or 64 lowercase hex characters), not %s", *shaFlag)
	}
	repo, err := a.mainCheckout(ctx, *repoFlag)
	if err != nil {
		return fail("%v", err)
	}
	def, err := repo.DefaultBranch(ctx)
	if err != nil {
		return fail("%v", err)
	}
	if def == "" {
		return fail("the default branch of %s is unknown", repo.Dir)
	}
	w, err := a.openWorkPlain(ctx, repo.Dir, true)
	if err != nil {
		return fail("%v", err)
	}
	t, err := w.st.Task(ctx, pos[0])
	if err != nil {
		return fail("%v", err)
	}
	out.Slug = t.Slug
	branch := w.branch(t)
	tip := *shaFlag
	if tip == "" {
		if branch == "" {
			return fail("task %s has no branch; pass --sha", t.Slug)
		}
		oid, ok, err := repo.ResolveRef(ctx, "refs/heads/"+branch)
		if err != nil {
			return fail("%v", err)
		}
		if !ok {
			return fail("no local branch %s; pass --sha", branch)
		}
		tip = oid
	}
	out.SHA = tip
	in := landed.Input{DefaultBranch: def, Branch: branch, Tip: tip, PR: t.PR}
	if *online {
		f, err := a.forge(ctx, repo.Dir)
		if err != nil {
			return fail("%v", err)
		}
		in.Forge = f
	}
	res, err := landed.Check(ctx, repo, in)
	if err != nil {
		return fail("%v", err)
	}
	out.Landed, out.Proof = res.Landed, res.Proof
	code := 1
	if res.Landed {
		code = 0
	}
	if jsonOut {
		a.printJSON(out)
		return code
	}
	if res.Landed {
		_, _ = fmt.Fprintf(a.stdout, "landed %s (%s)\n", short(tip), res.Proof)
	} else {
		_, _ = fmt.Fprintf(a.stdout, "not landed %s\n", short(tip))
	}
	return code
}
