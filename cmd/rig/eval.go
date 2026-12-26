package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/eval"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
)

const evalUsage = `usage: rig eval add <task> --stage <s> --verdict <v> --sha <full sha> [--claim <id>] [--evidence <ref>]... [--base <sha>]
           [--mode full|incremental] [--range <a>..<b>] [--spec <rev>] [--run <id>] [--criterion <id>=<verdict>]...
           [--flake <test>[=<disposition>]]... [--skip <reason>=<n>]... [--actor <name>] [--once <k>] [--json] [--repo <dir>]
       rig eval list <task> [--stage <s>] [--json] [--repo <dir>]
       rig eval stats [--since <when>] [--ignore <verdict>]... [--json] [--repo <dir>]`

// evalCmd implements `rig eval add|list|stats`.
func (a *app) evalCmd(ctx context.Context, args []string) int {
	if len(args) > 0 {
		ctx = withCmd(ctx, "eval "+args[0])
	}
	if len(args) == 0 {
		return a.groupHelp("eval", "")
	}
	switch args[0] {
	case "add":
		return a.evalAdd(ctx, args[1:])
	case "list":
		return a.evalList(ctx, args[1:])
	case "stats":
		return a.evalStats(ctx, args[1:])
	}
	return a.groupHelp("eval", args[0])
}

// evalAdd records a verdict. Exit 0: recorded. Exit 1: refused (eval-refused,
// sha-unknown, claim-held, claim-superseded), nothing written. Exit 2: usage
// or any other error.
func (a *app) evalAdd(ctx context.Context, args []string) int {
	const cmd = "eval add"
	orig := args
	args, rep, err := takeRepeated(args, []string{"--evidence", "--criterion", "--flake", "--skip"},
		[]string{"--stage", "--verdict", "--sha", "--claim", "--base", "--mode", "--range", "--spec", "--run", "--repo", "--actor", "--role", "--once"})
	if err != nil {
		return a.failUsage(cmd, "%v", err)
	}
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, cmd, orig)
	repoFlag, jsonOut := fs.str("--repo"), fs.boolean("--json")
	stage, verdict, sha, claimID := fs.str("--stage"), fs.str("--verdict"), fs.str("--sha"), fs.str("--claim")
	base, mode, rng, spec, run := fs.str("--base"), fs.str("--mode"), fs.str("--range"), fs.str("--spec"), fs.str("--run")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 || *stage == "" || *verdict == "" || *sha == "" {
		return a.fail(cmd, "%s", evalUsage)
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	d := store.EvalData{Stage: *stage, Verdict: *verdict, Sha: *sha, Claim: *claimID,
		Base: *base, Mode: *mode, Range: *rng, Spec: *spec, Run: *run, Evidence: rep["--evidence"]}
	if !task.FullCommitID(d.Sha) {
		return a.failUsage(cmd, "--sha must be the full commit id (40 or 64 lowercase hex characters), not %s", d.Sha)
	}
	if d.Mode != "" && d.Mode != "full" && d.Mode != "incremental" {
		return a.failUsage(cmd, "--mode must be full or incremental, not %q", d.Mode)
	}
	for _, e := range d.Evidence {
		if strings.TrimSpace(e) == "" {
			return a.failUsage(cmd, "--evidence must not be empty")
		}
	}
	for _, kv := range rep["--criterion"] {
		id, v, ok := strings.Cut(kv, "=")
		if _, dup := d.Criteria[id]; !ok || id == "" || v == "" || dup {
			return a.failUsage(cmd, "--criterion %q: want <id>=<verdict>, each id once", kv)
		}
		if d.Criteria == nil {
			d.Criteria = map[string]string{}
		}
		d.Criteria[id] = v
	}
	for _, kv := range rep["--flake"] {
		test, disp, _ := strings.Cut(kv, "=")
		if test == "" {
			return a.failUsage(cmd, "--flake %q: want <test>[=<disposition>]", kv)
		}
		d.Flakes = append(d.Flakes, store.Flake{Test: test, Disposition: disp})
	}
	for _, kv := range rep["--skip"] {
		reason, n, ok := strings.Cut(kv, "=")
		count, convErr := strconv.Atoi(n)
		if !ok || reason == "" || convErr != nil || count < 0 {
			return a.failUsage(cmd, "--skip %q: want <reason>=<n>", kv)
		}
		d.Skips = append(d.Skips, store.Skip{Reason: reason, Count: count})
	}
	w, err := a.openWork(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	if err := w.checkOnce(ctx, pos[0]); err != nil {
		return a.storeFail(cmd, err)
	}
	d.Repo = eval.RepoOf(ctx, w.repo)
	rec, err := eval.Add(ctx, w.st, w.wf, w.repo, pos[0], a.actor(ctx, w.dir), d)
	if err != nil {
		var r *eval.RefusedError
		if errors.As(err, &r) {
			return a.claimRefused(cmd, pos[0], r.Code, r.Msg, nil)
		}
		return a.storeFail(cmd, err)
	}
	if *jsonOut {
		return a.printJSON(rec)
	}
	_, _ = fmt.Fprintf(a.stdout, "%s  %s  %s  %s  on %s\n", rec.Short, rec.Stage, rec.Verdict, rec.Sha, pos[0])
	return 0
}

func (a *app) evalList(ctx context.Context, args []string) int {
	const cmd = "eval list"
	fs := newFlags()
	repoFlag, jsonOut, stage := fs.str("--repo"), fs.boolean("--json"), fs.str("--stage")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail(cmd, "%s", evalUsage)
	}
	w, err := a.openWork(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	t, err := w.st.Task(ctx, pos[0])
	if err != nil {
		return a.storeFail(cmd, err)
	}
	h, err := w.head(ctx, t)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	rows, err := eval.List(ctx, w.repo, t, h, *stage)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	if *jsonOut {
		return a.printJSON(rows)
	}
	for _, r := range rows {
		line := fmt.Sprintf("%s  %s  %s  %s  %s  %s", r.Short, r.Stage, r.Verdict, r.Sha, r.Actor, r.Created.UTC().Format("2006-01-02T15:04:05Z"))
		if r.Superseded {
			line += "  superseded"
		}
		if r.Stale {
			line += "  stale: " + r.StaleReason
		}
		_, _ = fmt.Fprintln(a.stdout, line)
	}
	return 0
}

// evalStats reports what each declared stage rejected, over every task. It
// reads the store and the workflow only. Exit 0: reported. Exit 2: any error.
func (a *app) evalStats(ctx context.Context, args []string) int {
	const cmd = "eval stats"
	args, rep, err := takeRepeated(args, []string{"--ignore"}, []string{"--since", "--repo"})
	if err != nil {
		return a.failUsage(cmd, "%v", err)
	}
	fs := newFlags()
	repoFlag, jsonOut, sinceFlag := fs.str("--repo"), fs.boolean("--json"), fs.str("--since")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 0 {
		return a.fail(cmd, "%s", evalUsage)
	}
	var since *time.Time
	if slices.Contains(fs.given, "--since") {
		at, err := time.Parse(time.DateOnly, *sinceFlag)
		if err != nil {
			at, err = time.Parse(time.RFC3339, *sinceFlag)
		}
		if err != nil {
			return a.failUsage(cmd, "--since must be YYYY-MM-DD or an RFC 3339 time, not %q", *sinceFlag)
		}
		since = &at
	}
	ignore := rep["--ignore"]
	for _, v := range ignore {
		if strings.TrimSpace(v) == "" {
			return a.failUsage(cmd, "--ignore must not be empty")
		}
	}
	w, err := a.openWorkPlain(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	tasks, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return a.storeFail(cmd, err)
	}
	s := eval.Stats(w.wf, tasks, since, ignore)
	if *jsonOut {
		return a.printJSON(s)
	}
	a.printStats(s)
	return 0
}

// printStats writes the table, then the undeclared records if there are any.
func (a *app) printStats(s eval.Statistics) {
	counts := func(m map[string]int, none string) string {
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(m)) {
			parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
		}
		if len(parts) == 0 {
			return none
		}
		return strings.Join(parts, ", ")
	}
	if len(s.Stages) == 0 {
		_, _ = fmt.Fprintln(a.stdout, "the workflow declares no eval stages")
	} else {
		width := len("stage")
		for _, st := range s.Stages {
			width = max(width, len(st.Stage))
		}
		_, _ = fmt.Fprintf(a.stdout, "%-*s  records  tasks  ignored  rejected  had passed\n", width, "stage")
		for _, st := range s.Stages {
			_, _ = fmt.Fprintf(a.stdout, "%-*s  %7d  %5d  %7d  %8d  %s\n",
				width, st.Stage, st.Records, st.Tasks, st.Ignored, st.Rejected, counts(st.HadPassed, "-"))
		}
	}
	if len(s.Undeclared) > 0 {
		_, _ = fmt.Fprintf(a.stdout, "undeclared: %s\n", counts(s.Undeclared, ""))
	}
}
