package main

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/AindriuB/rig/internal/claim"
	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/proc"
	"github.com/AindriuB/rig/internal/situation"
)

const situationUsage = "usage: rig task situation <task> [--pid <n>] [--session <id>] [--offline] [--json] [--repo <dir>]"

// taskSituation implements `rig task situation`: one read of the facts a
// session judges a task from. It prints one JSON document with or without
// --json and writes nothing. Exit 0: reported, even for a dead asker pid.
// Exit 2: usage or any other error.
func (a *app) taskSituation(ctx context.Context, args []string) int {
	const cmd = "task situation"
	fs := newFlags()
	repo, pid, session := fs.str("--repo"), fs.str("--pid"), fs.str("--session")
	offline, _ := fs.boolean("--offline"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail(cmd, "%s", situationUsage)
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail(cmd, err)
	}
	in := situation.Input{Start: proc.StartTime}
	pidIn := *pid
	if pidIn == "" {
		pidIn = strings.TrimSpace(a.getenv(envClaimPID))
	}
	// A dead or unparseable asker pid is treated as no pid: the report stands.
	if pidIn != "" {
		if h, err := a.claimHolder(pidIn, *session); err == nil {
			in.Asker = &h
		}
	}
	if in.Asker == nil {
		if home, err := a.homeDir(); err == nil {
			in.Machine, _ = claim.MachineID(filepath.Join(home, config.Dir))
		}
	}
	if in.Findings, err = w.st.Findings(ctx, t.ID); err != nil {
		return a.storeFail(cmd, err)
	}
	if in.Head, err = w.head(ctx, t); err != nil {
		return a.fail(cmd, "%v", err)
	}
	wts, err := w.repo.Worktrees(ctx)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	for _, wt := range wts {
		in.Worktrees = append(in.Worktrees, situation.Worktree{Path: wt.Path, Branch: wt.Branch})
	}
	in.Task, in.WF, in.Repo = t, w.wf, w.repo
	if !*offline {
		in.PR = func(ctx context.Context, n int) (situation.PRFacts, error) {
			f, err := a.forge(ctx, w.dir)
			if err != nil {
				return situation.PRFacts{}, err
			}
			pr, err := f.ViewPR(ctx, strconv.Itoa(n))
			return situation.PRFacts{State: string(pr.State), HeadSHA: pr.HeadSHA}, err
		}
	}
	doc, err := situation.Build(ctx, in)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	return a.printJSON(doc)
}
