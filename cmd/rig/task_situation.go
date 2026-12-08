package main

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/AindriuB/rig/internal/claim"
	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/proc"
	"github.com/AindriuB/rig/internal/situation"
)

const situationUsage = "usage: rig task situation <task> [--pid <n>] [--session <id>] [--offline] [--json] [--repo <dir>]"

// taskSituation implements `rig task situation`: one read of the facts a
// session judges a task from. It prints one JSON document with or without
// --json and writes nothing. Exit 0: reported. Exit 1: the holder is invalid.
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
	in := situation.Input{Start: proc.StartTime}
	pidIn := *pid
	if pidIn == "" {
		pidIn = strings.TrimSpace(a.getenv(envClaimPID))
	}
	if pidIn != "" {
		h, err := a.claimHolder(pidIn, *session)
		if err != nil {
			if code, ok := errcode.Of(err); ok && code == errcode.HolderInvalid {
				return a.claimRefused(cmd, pos[0], code, err.Error(), nil)
			}
			return a.fail(cmd, "%v", err)
		}
		in.Asker = &h
	} else if home, err := a.homeDir(); err == nil {
		// Without a pid the asker is nobody: it only needs this machine's id.
		in.Machine, _ = claim.MachineID(filepath.Join(home, config.Dir))
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail(cmd, err)
	}
	if in.Findings, err = w.st.Findings(ctx, t.ID); err != nil {
		return a.storeFail(cmd, err)
	}
	if in.Head, err = w.head(ctx, t); err != nil {
		return a.fail(cmd, "%v", err)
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
