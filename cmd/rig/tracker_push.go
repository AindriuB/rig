package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/trackersync"
	"github.com/AindriuB/rig/internal/workflow"
)

const pushSettle = trackersync.Settle

const pushUsage = "usage: rig tracker push <task> [--tree] [--dry-run] [--actor <name>] [--json] [--repo <dir>]"

type (
	pushOut  = trackersync.Out
	pushItem = trackersync.Item
)

// pushLock wraps the package's lock so tests keep their lowercase release.
type pushLock struct{ l *trackersync.Lock }

func (p *pushLock) release() { p.l.Release() }

func tryPushLockAt(path string) (*pushLock, error) {
	l, err := trackersync.TryLockAt(path)
	if err != nil {
		return nil, err
	}
	return &pushLock{l}, nil
}

func pushRepoName(common string) string { return trackersync.RepoName(common) }

func pushLabelPart(s string, limit int) string { return trackersync.LabelPart(s, limit) }

func pushMarker(repo string, t store.Task) string { return trackersync.Marker(repo, t) }

func pendingAttach(log []store.Event, l trackerLink, key string) (string, bool) {
	return trackersync.PendingAttach(log, trackersync.Link(l), key)
}

func acceptanceOf(wf *workflow.Workflow, t store.Task) []string {
	return trackersync.AcceptanceOf(wf, t)
}

// trackerPush implements `rig tracker push`. Exit codes: 0 pushed (or nothing
// to push); 1 refused before any write (a type, depth or tracker-type rule);
// 2 any other error, including a create that failed part way.
func (a *app) trackerPush(ctx context.Context, args []string) int {
	const cmd = "tracker push"
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	repo := fs.str("--repo")
	tree, dry, asJSON := fs.boolean("--tree"), fs.boolean("--dry-run"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail(cmd, "%s", pushUsage)
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	w, err := a.openWorkPlain(ctx, *repo, true)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	tr, spec, err := a.selectTracker(ctx, w.dir)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	res, err := trackersync.Push(ctx, trackersync.Input{
		Store: w.st, Workflow: w.wf, Tracker: tr,
		Link:           trackersync.Link(spec.Link),
		WithAcceptance: spec.Jira.AcceptanceField != "",
		CommonDir:      w.repo.CommonDir,
		Now:            a.now,
		LinkMismatch: func(ext *store.External, l trackersync.Link) string {
			return linkMismatch(ext, trackerSpec{Link: trackerLink(l)})
		},
		TreeViews:   treeViews,
		OwnedValues: ownedValues,
		CheckKey:    checkIssueKey,
		Task:        pos[0],
		Tree:        *tree,
		DryRun:      *dry,
	})
	for _, m := range res.Messages {
		_, _ = fmt.Fprintf(a.stderr, "rig %s: %s\n", cmd, m)
	}
	var se *trackersync.StoreError
	switch {
	case errors.As(err, &se):
		return a.storeFail(cmd, se.Err)
	case err != nil:
		return a.fail(cmd, "%v", err)
	case len(res.Refusals) > 0:
		return a.refusePush(cmd, res.Refusals)
	}
	return a.pushReport(cmd, res.Out, *asJSON, res.Failed)
}

// refusePush prints the refusals, one per line, and returns exit 1.
func (a *app) refusePush(cmd string, refusals []string) int {
	for _, r := range refusals {
		_, _ = fmt.Fprintf(a.stderr, "rig %s: %s\n", cmd, r)
	}
	_, _ = fmt.Fprintf(a.stderr, "rig %s: nothing was created\n", cmd)
	return 1
}

// pushReport prints the outcome and returns the exit code.
func (a *app) pushReport(cmd string, out pushOut, asJSON, failed bool) int {
	if asJSON {
		if code := a.printJSON(out); code != 0 {
			return code
		}
	} else {
		if out.DryRun {
			_, _ = fmt.Fprintln(a.stdout, "dry run: nothing is created or written")
		}
		line := func(it pushItem) {
			s := fmt.Sprintf("%s  %s", it.Task, it.Status)
			if it.Key != "" {
				s += "  " + mdLine(it.Key)
			}
			if it.Type != "" {
				s += "  " + mdLine(it.Type)
			}
			if it.Parent != "" {
				s += "  under " + mdLine(it.Parent)
			}
			_, _ = fmt.Fprintf(a.stdout, "%s  %s\n", s, mdLine(it.Title))
			if it.Error != "" {
				_, _ = fmt.Fprintf(a.stdout, "  error: %s\n", mdLine(it.Error))
			}
			if it.Payload != nil {
				b, _ := json.Marshal(it.Payload)
				_, _ = fmt.Fprintf(a.stdout, "  payload: %s\n", b)
			}
		}
		for _, group := range [][]pushItem{out.Pushed, out.Skipped, out.NotPushed} {
			for _, it := range group {
				line(it)
			}
		}
		if len(out.Pushed)+len(out.Skipped)+len(out.NotPushed) > 0 && len(out.Pushed)+len(out.NotPushed) == 0 {
			_, _ = fmt.Fprintln(a.stdout, "nothing to push")
		}
	}
	if failed {
		return 2
	}
	return 0
}
