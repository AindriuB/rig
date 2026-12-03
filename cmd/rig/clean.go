package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/clean"
	"github.com/AindriuB/rig/internal/store"
)

const cleanUsage = "usage: rig clean [--repo <dir>] [--apply] [--online] [--fetch] [--dropped] [--min-age <dur>]\n" +
	"       [--keep <branch>]... [--include-ignored] [--no-open-files-check] [--no-sizes]\n" +
	"       [--branch <exact> [--sha <expected head>]] [--json]"

// defaultMinAge is how recently changed a worktree must be to be kept.
const defaultMinAge = 24 * time.Hour

// cleanOut is the JSON document of `rig clean`; Error is set when the run
// could not finish (exit 2).
type cleanOut struct {
	Error string `json:"error,omitempty"`
	clean.Report
}

// cleanCmd implements `rig clean`: one sweep of one repository.
//
// Exit 0: the run finished and nothing failed. Exit 1: an item failed under
// --apply, or the single target was kept. Exit 2: usage or an environment
// error; nothing was changed unless earlier items had already been removed.
func (a *app) cleanCmd(ctx context.Context, args []string) int {
	const cmd = "clean"
	asJSON := slices.Contains(args, "--json")
	// fail prints the message and, under --json, the one document.
	fail := func(rep *clean.Report, format string, v ...any) int {
		msg := fmt.Sprintf(format, v...)
		if asJSON {
			out := cleanOut{Error: msg}
			if rep != nil {
				out.Report = *rep
			}
			if out.Items == nil {
				out.Items = []clean.Item{}
			}
			a.printJSON(out)
		}
		return a.fail(cmd, "%s", msg)
	}

	rest, rep, err := splitRepeated(args, []string{"--keep"}, []string{"--repo", "--min-age", "--branch", "--sha"})
	if err != nil {
		return fail(nil, "%v", err)
	}
	fs := newFlags()
	repoFlag, minAge, branch, sha := fs.str("--repo"), fs.str("--min-age"), fs.str("--branch"), fs.str("--sha")
	apply, online, fetch, dropped := fs.boolean("--apply"), fs.boolean("--online"), fs.boolean("--fetch"), fs.boolean("--dropped")
	incl, noOpen, noSizes := fs.boolean("--include-ignored"), fs.boolean("--no-open-files-check"), fs.boolean("--no-sizes")
	fs.boolean("--json")
	pos, err := fs.parse(rest)
	if err != nil || len(pos) != 0 {
		if err != nil {
			return fail(nil, "%v\n%s", err, cleanUsage)
		}
		return fail(nil, "%s", cleanUsage)
	}
	opts := clean.Options{
		Apply: *apply, Online: *online, Fetch: *fetch, Dropped: *dropped, IncludeIgnored: *incl,
		NoOpenFiles: *noOpen, NoSizes: *noSizes, Keep: rep["--keep"], Branch: *branch, SHA: *sha, MinAge: defaultMinAge,
	}
	if (slices.Contains(fs.given, "--branch") || *sha != "") && *branch == "" {
		return fail(nil, "--sha needs --branch, and --branch needs a name\n%s", cleanUsage)
	}
	if slices.Contains(fs.given, "--min-age") {
		d, err := time.ParseDuration(*minAge)
		if err != nil || d < 0 {
			return fail(nil, "--min-age must be a duration such as 24h, or 0: %q", *minAge)
		}
		opts.MinAge = d
	}

	repo, err := a.mainCheckout(ctx, *repoFlag)
	if err != nil {
		return fail(nil, "%v", err)
	}
	def, err := repo.DefaultBranch(ctx)
	if err != nil {
		return fail(nil, "%v", err)
	}
	layers, _, _, err := openLayers(ctx, repo.Dir, a.homeDir)
	if err != nil {
		return fail(nil, "read config: %v", err)
	}
	opts.Disposable, opts.BuildDirs = layers.CleanDisposable(), layers.CleanBuildDirs()

	w, err := a.openWorkPlain(ctx, repo.Dir, true)
	if err != nil {
		return fail(nil, "%v", err)
	}
	all, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return fail(nil, "%v", err)
	}
	tasks := make([]clean.Task, 0, len(all))
	for _, t := range all {
		tasks = append(tasks, clean.Task{Slug: t.Slug, Branch: w.branch(t), State: t.State, MergedSHA: t.Shas["merged"], PR: t.PR})
	}
	in := clean.Input{
		Repo: repo, Current: a.cwd, Default: def, Tasks: tasks, Opts: opts,
		IsMerged:  func(state string) bool { return state == "merged" },
		IsDropped: func(state string) bool { return w.wf.States[state].Drop },
	}
	if *online {
		f, err := a.forge(ctx, repo.Dir)
		if err != nil {
			return fail(nil, "%v", err)
		}
		in.Forge = f
	}

	report, err := clean.Run(ctx, in)
	if err != nil {
		if errors.Is(err, clean.ErrNoDefault) {
			return fail(report, "the default branch of %s is unknown; nothing was changed", repo.Dir)
		}
		return fail(report, "%v", err)
	}
	if asJSON {
		a.printJSON(cleanOut{Report: *report})
	} else {
		a.printCleanText(report)
	}
	if report.Failed || report.TargetKept {
		return 1
	}
	return 0
}

// printCleanText prints one line per item, then the freed total.
func (a *app) printCleanText(r *clean.Report) {
	if r.Checks.OpenFiles == "unavailable" {
		_, _ = fmt.Fprintln(a.stderr, "rig clean: open files could not be checked; items are kept as open-files-unknown (or pass --no-open-files-check)")
	}
	for _, it := range r.Items {
		target := it.Path
		if it.Kind == clean.KindBranch || target == "" {
			target = it.Branch
		}
		line := []string{it.Action, it.Kind, target}
		if it.Proof != "" {
			line = append(line, "proof="+it.Proof)
		}
		if it.Reason != "" {
			line = append(line, "reason="+it.Reason)
		}
		if it.Unlanded != nil {
			line = append(line, fmt.Sprintf("unlanded=%d", *it.Unlanded))
		}
		if len(it.Ignored) > 0 {
			paths := make([]string, len(it.Ignored))
			for i, p := range it.Ignored {
				paths[i] = p.Path
			}
			line = append(line, "ignored="+strings.Join(paths, ","))
		}
		if it.Message != "" {
			line = append(line, "("+it.Message+")")
		}
		_, _ = fmt.Fprintln(a.stdout, strings.Join(line, "  "))
	}
	verb := "would free"
	if r.Applied {
		verb = "freed"
	}
	_, _ = fmt.Fprintf(a.stdout, "%s %d bytes\n", verb, r.FreedBytes)
}
