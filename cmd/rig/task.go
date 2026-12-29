package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/proc"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
	"github.com/AindriuB/rig/internal/workflow"
)

const (
	// maxBodyFile is the most `rig task new --body-file` reads.
	maxBodyFile = 64 << 10
	// maxSlug is the longest task slug.
	maxSlug = store.MaxSlug

	// envEditorNoTTY, set to 1 in the app's environment, lets `rig task edit`
	// run without a terminal. It is for tests only.
	envEditorNoTTY = "RIG_EDITOR_NO_TTY"
)

var slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// checkSlug is the usage error for a --slug a new task may not have.
func checkSlug(s string) error {
	if len(s) > maxSlug || !slugRE.MatchString(s) {
		return errcode.Usagef("--slug must be 1 to %d characters of a-z, 0-9 and -, and must not start with -", maxSlug)
	}
	return nil
}

// task implements `rig task`: new, show, list, move, set, count, usage, is,
// log and edit. Exit codes: 0 done; 1 refused by a gate or the workflow (and, for
// `is`, "not in that state"); 2 usage, a missing task or any other error.
func (a *app) task(ctx context.Context, args []string) int {
	if len(args) > 0 {
		ctx = withCmd(ctx, "task "+args[0])
	}
	if len(args) == 0 {
		return a.groupHelp("task", "")
	}
	rest := args[1:]
	switch args[0] {
	case "new":
		return a.taskNew(ctx, rest)
	case "show":
		return a.taskShow(ctx, rest)
	case "list":
		return a.taskList(ctx, rest)
	case "graph":
		return a.taskGraph(ctx, rest)
	case "move":
		return a.taskMove(ctx, rest)
	case "drop":
		return a.taskDrop(ctx, rest)
	case "claim":
		return a.taskClaim(ctx, rest)
	case "set":
		return a.taskSet(ctx, rest)
	case "count":
		return a.taskCount(ctx, rest)
	case "spend":
		return a.taskSpend(ctx, rest)
	case "usage":
		return a.taskUsage(ctx, rest)
	case "situation":
		return a.taskSituation(ctx, rest)
	case "is":
		return a.taskIs(ctx, rest)
	case "log":
		return a.taskLog(ctx, rest)
	case "edit":
		return a.taskEdit(ctx, rest)
	case "parent":
		return a.taskParent(ctx, rest)
	case "link":
		return a.taskLink(ctx, rest)
	case "unlink":
		return a.taskUnlink(ctx, rest)
	case "start":
		return a.taskStart(ctx, rest)
	case "finish":
		return a.taskFinish(ctx, rest)
	case "landed":
		return a.taskLanded(ctx, rest)
	}
	return a.groupHelp("task", args[0])
}

// splitRepeated takes the repeatable string flags in repeated out of args
// (`--name value` and `--name=value`) and returns what is left, with their
// values in order. The flags in others take a value too: it is skipped, so a
// value that looks like a repeated flag is not mistaken for one.
func splitRepeated(args, repeated, others []string) (rest []string, vals map[string][]string, err error) {
	vals = map[string][]string{}
	for i := 0; i < len(args); i++ {
		name, val, hasVal := strings.Cut(args[i], "=")
		switch {
		case slices.Contains(repeated, name):
			if !hasVal {
				if i+1 >= len(args) {
					return nil, nil, fmt.Errorf("%s needs a value", name)
				}
				i++
				val = args[i]
			}
			vals[name] = append(vals[name], val)
		case slices.Contains(others, name):
			rest = append(rest, args[i])
			if !hasVal && i+1 < len(args) {
				i++
				rest = append(rest, args[i])
			}
		default:
			rest = append(rest, args[i])
		}
	}
	return rest, vals, nil
}

// openTask opens the store and workflow and resolves ref to a task.
func (a *app) openTask(ctx context.Context, repoFlag, ref string) (*work, store.Task, error) {
	w, err := a.openWork(ctx, repoFlag, true)
	if err != nil {
		return nil, store.Task{}, err
	}
	t, err := w.st.Task(ctx, ref)
	if err != nil {
		return nil, store.Task{}, err
	}
	if err := w.checkOnce(ctx, t.ID); err != nil {
		return nil, store.Task{}, err
	}
	return w, t, nil
}

func (a *app) taskNew(ctx context.Context, args []string) int {
	orig := args
	args, rep, err := splitRepeated(args, []string{"--field"}, []string{"--slug", "--title", "--body", "--body-file", "--repo", "--from", "--state"})
	if err != nil {
		return a.fail("task new", "%v", err)
	}
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "task new", orig)
	slug, title, body, bodyFile, repo := fs.str("--slug"), fs.str("--title"), fs.str("--body"), fs.str("--body-file"), fs.str("--repo")
	from, state := fs.str("--from"), fs.str("--state")
	asJSON := fs.boolean("--json")
	if pos, err := fs.parse(args); err != nil || len(pos) > 0 || (*from == "" && *state != "") {
		return a.fail("task new", "usage: rig task new --slug <s> --title <text> [--body <text> | --body-file <path>] [--field <name>=<value>]... [--actor <name>] [--once <k>] [--json] [--repo <dir>]\n       rig task new --from [<kind>:]<key> [--state <s>] [--slug <s>] [--field <name>=<value>]... [--actor <name>] [--once <k>] [--json] [--repo <dir>]")
	}
	if err := actorOK(); err != nil {
		return a.fail("task new", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("task new", "%v", err)
	}
	if *from != "" {
		if *title != "" || *body != "" || *bodyFile != "" {
			return a.failUsage("task new", "--from takes the title and body from the issue: drop --title, --body and --body-file")
		}
		return a.taskNewFrom(ctx, *repo, *from, *state, *slug, rep["--field"], *asJSON)
	}
	if err := checkSlug(*slug); err != nil {
		return a.fail("task new", "%v", err)
	}
	if strings.TrimSpace(*title) == "" {
		return a.failUsage("task new", "--title is required")
	}
	if *body != "" && *bodyFile != "" {
		return a.failUsage("task new", "--body and --body-file are exclusive")
	}
	text := *body
	if *bodyFile != "" {
		p := *bodyFile
		if !filepath.IsAbs(p) {
			p = filepath.Join(a.cwd, p)
		}
		f, err := os.Open(p)
		if err != nil {
			return a.fail("task new", "%v", err)
		}
		b, err := io.ReadAll(io.LimitReader(f, maxBodyFile+1))
		_ = f.Close()
		if err != nil {
			return a.fail("task new", "read %s: %v", p, err)
		}
		if len(b) > maxBodyFile {
			return a.failUsage("task new", "--body-file is larger than %d KiB", maxBodyFile>>10)
		}
		text = string(b)
	}
	w, err := a.openWork(ctx, *repo, true)
	if err != nil {
		return a.storeFail("task new", err)
	}
	fields, err := task.ParseFieldArgs(w.wf, rep["--field"], false)
	if err != nil {
		return a.fail("task new", "%v", errcode.New(errcode.Usage, err))
	}
	// The branch is not set here: it comes from the workflow's template and
	// the short id, which the store assigns, so it is derived when read.
	t, err := w.st.CreateTask(ctx, store.NewTask{
		Slug: *slug, Title: *title, Body: text, Fields: fields,
		Workflow: store.WorkflowRef{Name: w.wf.Name, Version: w.wf.Version},
		Initial:  w.wf.Initial,
	})
	if err != nil {
		return a.storeFail("task new", err)
	}
	a.warnPaths(ctx, "task new", w, fieldValues(w.wf.Fields, rep["--field"]), false)
	return a.printTask(ctx, "task new", w, t, *asJSON)
}

// printTask prints a task as JSON, or as a one-line summary.
func (a *app) printTask(ctx context.Context, cmd string, w *work, t store.Task, asJSON bool) int {
	v, err := w.view(ctx, t)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	if asJSON {
		return a.printJSON(v)
	}
	_, _ = fmt.Fprintf(a.stdout, "%s  %s  %s\n", taskName(v.Slug, v.Short), v.State, v.Title)
	return 0
}

func (a *app) taskShow(ctx context.Context, args []string) int {
	fs := newFlags()
	repo := fs.str("--repo")
	ff := addFormatFlags(fs)
	findings, notes, history, children := fs.boolean("--findings"), fs.boolean("--notes"), fs.boolean("--history"), fs.boolean("--children")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail("task show", "usage: rig task show <task> [--findings] [--notes] [--history] [--children] [--format text|markdown|json] [--repo <dir>]")
	}
	format, err := ff.resolveArgs(args)
	if err != nil {
		return a.fail("task show", "%v", err)
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail("task show", err)
	}
	v, err := w.view(ctx, t)
	if err != nil {
		return a.storeFail("task show", err)
	}
	var kids []workflow.TaskView
	if *children {
		if kids, err = a.childViews(ctx, w, t); err != nil {
			return a.storeFail("task show", err)
		}
	}
	if format == formatJSON {
		if *children {
			return a.printJSON(showChildren{v, kids})
		}
		return a.printJSON(v)
	}
	if format == formatMarkdown {
		code := a.taskShowMarkdown(ctx, w, t, v, *findings, *notes, *history)
		if code == 0 && *children {
			_, _ = fmt.Fprint(a.stdout, "\n"+renderChildrenMD(kids))
		}
		return code
	}
	out := a.stdout
	_, _ = fmt.Fprintf(out, "# %s\n\n", v.Title)
	st := w.wf.States[v.State]
	line := fmt.Sprintf("%s  state: %s", taskName(v.Slug, v.Short), v.State)
	if st.Action != "" {
		line += "  action: " + st.Action
	}
	if st.Who != "" {
		line += "  who: " + st.Who
	}
	_, _ = fmt.Fprintln(out, line)
	if v.State != v.RecordedState {
		_, _ = fmt.Fprintf(out, "recorded state: %s\n", v.RecordedState)
	}
	meta := "branch: " + v.Branch
	if v.PR > 0 {
		meta += "  pr: #" + strconv.Itoa(v.PR)
	}
	if v.HeadSha != "" {
		meta += "  head: " + short(v.HeadSha)
	}
	if v.Reason != "" {
		meta += "  reason: " + v.Reason
	}
	_, _ = fmt.Fprintln(out, meta)
	if v.Body != "" {
		_, _ = fmt.Fprintf(out, "\n## Body\n\n%s\n", strings.Trim(v.Body, "\n"))
	}
	if len(v.Fields) > 0 {
		_, _ = fmt.Fprint(out, "\n## Fields\n\n")
		for _, n := range sortedNames(v.Fields) {
			_, _ = fmt.Fprintf(out, "- %s: %s\n", n, renderValue(v.Fields[n]))
		}
	}
	if len(v.Counters) > 0 {
		_, _ = fmt.Fprint(out, "\n## Counters\n\n")
		for _, n := range sortedNames(v.Counters) {
			_, _ = fmt.Fprintf(out, "- %s: %d\n", n, v.Counters[n])
		}
	}
	if len(v.Usage) > 0 {
		_, _ = fmt.Fprint(out, "\n## Usage\n\n"+usageText(v.Usage))
	}
	if *findings {
		fl, err := w.st.Findings(ctx, t.ID)
		if err != nil {
			return a.storeFail("task show", err)
		}
		_, _ = fmt.Fprint(out, "\n## Findings\n\n")
		for _, f := range fl {
			loc := ""
			if f.Path != "" {
				loc = "  " + f.Path
			}
			_, _ = fmt.Fprintf(out, "%s  %s  %s%s\n%s%s", findingName(f.Summary, f.Short), f.Severity, f.Status, loc, findingFull(f.Summary), resolutionText(f.Resolution))
		}
		if len(fl) == 0 {
			_, _ = fmt.Fprintln(out, "none")
		}
	}
	if *notes {
		nl, err := w.st.Notes(ctx, store.NoteFilter{Task: t.ID})
		if err != nil {
			return a.storeFail("task show", err)
		}
		_, _ = fmt.Fprint(out, "\n## Notes\n\n")
		for _, n := range nl {
			_, _ = fmt.Fprintf(out, "- %s [%s] %s\n", n.Created.Format("2006-01-02 15:04"), n.Kind, n.Text)
		}
		if len(nl) == 0 {
			_, _ = fmt.Fprintln(out, "none")
		}
	}
	if *history {
		evs, err := w.st.Events(ctx, t.ID)
		if err != nil {
			return a.storeFail("task show", err)
		}
		_, _ = fmt.Fprint(out, "\n## History\n\n")
		n := 0
		for _, e := range evs {
			if e.Kind != store.KindTransition {
				continue
			}
			var d store.TransitionData
			if json.Unmarshal(e.Data, &d) != nil {
				continue
			}
			n++
			extra := ""
			if d.Sha != "" {
				extra += "  sha " + short(d.Sha)
			}
			if d.PR > 0 {
				extra += "  pr #" + strconv.Itoa(d.PR)
			}
			if d.Reason != "" {
				extra += "  reason: " + d.Reason
			}
			_, _ = fmt.Fprintf(out, "- %s  %s -> %s%s  (%s)\n", e.Time.Format("2006-01-02 15:04"), d.From, d.To, extra, e.Actor)
		}
		if n == 0 {
			_, _ = fmt.Fprintln(out, "none")
		}
	}
	if *children {
		_, _ = fmt.Fprint(out, "\n"+renderChildrenMD(kids))
	}
	return 0
}

// taskShowMarkdown prints `rig task show --format markdown`.
func (a *app) taskShowMarkdown(ctx context.Context, w *work, t store.Task, v workflow.TaskView, findings, notes, history bool) int {
	s := mdShow{View: v, ShowFind: findings, ShowNotes: notes, ShowHistory: history}
	if v.Parent != "" {
		if p, err := w.st.Task(ctx, v.Parent); err == nil {
			s.ParentShort = p.Short
		}
	}
	var err error
	if findings {
		if s.Findings, err = w.st.Findings(ctx, t.ID); err != nil {
			return a.storeFail("task show", err)
		}
	}
	if notes {
		if s.Notes, err = w.st.Notes(ctx, store.NoteFilter{Task: t.ID}); err != nil {
			return a.storeFail("task show", err)
		}
	}
	if history {
		evs, err := w.st.Events(ctx, t.ID)
		if err != nil {
			return a.storeFail("task show", err)
		}
		for _, e := range evs {
			var d store.TransitionData
			if e.Kind != store.KindTransition || json.Unmarshal(e.Data, &d) != nil {
				continue
			}
			s.History = append(s.History, mdHistory{Time: e.Time, From: d.From, To: d.To, Sha: d.Sha, PR: d.PR, Reason: d.Reason, Actor: e.Actor})
		}
	}
	_, _ = fmt.Fprint(a.stdout, renderShowMD(s))
	return 0
}

// sortedNames returns the keys of m in order.
func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (a *app) taskList(ctx context.Context, args []string) int {
	args, rep, err := splitRepeated(args, []string{"--state"}, []string{"--repo", "--parent"})
	if err != nil {
		return a.fail("task list", "%v", err)
	}
	fs := newFlags()
	repo := fs.str("--repo")
	ff := addFormatFlags(fs)
	all := fs.boolean("--all")
	shape := addListShape(fs)
	if pos, err := fs.parse(args); err != nil || len(pos) > 0 || shape.count(args) > 1 {
		return a.fail("task list", "usage: rig task list [--state <s>]... [--all] [--parent <task> | --roots | --tree] [--format text|markdown|json] [--repo <dir>]")
	}
	format, err := ff.resolveArgs(args)
	if err != nil {
		return a.fail("task list", "%v", err)
	}
	w, err := a.openWork(ctx, *repo, true)
	if err != nil {
		return a.storeFail("task list", err)
	}
	tasks, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return a.storeFail("task list", err)
	}
	states := rep["--state"]
	views := []workflow.TaskView{}
	for _, t := range tasks {
		v, err := w.view(ctx, t)
		if err != nil {
			return a.storeFail("task list", err)
		}
		if len(states) > 0 && !slices.Contains(states, v.State) {
			continue
		}
		if len(states) == 0 && !*all && w.wf.States[v.State].Final {
			continue
		}
		views = append(views, v)
	}
	var depths []int
	if shape.active(args) {
		if views, depths, err = a.shapeViews(ctx, w, shape, views); err != nil {
			return a.storeFail("task list", err)
		}
	}
	switch format {
	case formatJSON:
		return a.printJSON(views)
	case formatMarkdown:
		if *shape.tree {
			_, _ = fmt.Fprint(a.stdout, renderTreeMD(views, depths))
			return 0
		}
		shorts := make(map[string]string, len(tasks))
		for _, t := range tasks {
			shorts[t.ID] = t.Short
		}
		_, _ = fmt.Fprint(a.stdout, renderListMD(views, shorts))
		return 0
	}
	for i, v := range views {
		indent := ""
		if depths != nil {
			indent = strings.Repeat("  ", depths[i])
		}
		_, _ = fmt.Fprintf(a.stdout, "%s%s  %-10s  %s\n", indent, taskName(v.Slug, v.Short), v.State, v.Title)
	}
	return 0
}

// moveOut is `rig task move --json`: the task and the hook failures.
type moveOut struct {
	workflow.TaskView
	HookErrors []string `json:"hookErrors"`
}

func (a *app) taskMove(ctx context.Context, args []string) int {
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "task move", args)
	repo, sha, pr, reason := fs.str("--repo"), fs.str("--sha"), fs.str("--pr"), fs.str("--reason")
	claimID, releaseOnRefusal := fs.str("--claim"), fs.boolean("--release-on-refusal")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 2 {
		return a.fail("task move", "usage: rig task move <task> <state> [--sha <sha>] [--pr <n>] [--reason <text>] [--claim <id> [--release-on-refusal]] [--actor <name>] [--once <k>] [--json] [--repo <dir>]")
	}
	if *releaseOnRefusal && *claimID == "" {
		return a.failUsage("task move", "--release-on-refusal needs --claim")
	}
	if err := actorOK(); err != nil {
		return a.fail("task move", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("task move", "%v", err)
	}
	var wargs workflow.Args
	wargs.Sha, wargs.Reason, wargs.Claim = *sha, *reason, *claimID
	if *pr != "" {
		n, err := strconv.Atoi(*pr)
		if err != nil || n <= 0 {
			return a.failUsage("task move", "--pr must be a positive number, got %q", *pr)
		}
		wargs.PR = n
	}
	w, err := a.openWork(ctx, *repo, true)
	if err != nil {
		return a.storeFail("task move", err)
	}
	res, err := w.move(ctx, pos[0], pos[1], wargs)
	if err != nil {
		if *releaseOnRefusal {
			a.releaseOnRefusal(ctx, *repo, pos[0], pos[1], *claimID, err)
		}
		return a.storeFail("task move", err)
	}
	for _, msg := range res.warnings {
		_, _ = fmt.Fprintf(a.stderr, "rig task move: warning: %s\n", msg)
	}
	hookErrs := []string{}
	for _, he := range res.hookErrors {
		hookErrs = append(hookErrs, he.Error())
	}
	if *asJSON {
		return a.printJSON(moveOut{res.view, hookErrs})
	}
	_, _ = fmt.Fprintf(a.stdout, "%s  %s\n", taskName(res.view.Slug, res.view.Short), res.view.State)
	return 0
}

func (a *app) taskSet(ctx context.Context, args []string) int {
	orig := args
	args, rep, err := splitRepeated(args, []string{"--field"}, []string{"--repo"})
	if err != nil {
		return a.fail("task set", "%v", err)
	}
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "task set", orig)
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 || len(rep["--field"]) == 0 {
		return a.fail("task set", "usage: rig task set <task> --field <name>=<value>... [--actor <name>] [--once <k>] [--json] [--repo <dir>]")
	}
	if err := actorOK(); err != nil {
		return a.fail("task set", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("task set", "%v", err)
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail("task set", err)
	}
	vals, err := task.ParseFieldArgs(w.wf, rep["--field"], true)
	if err != nil {
		return a.fail("task set", "%v", errcode.New(errcode.Usage, err))
	}
	after, err := w.updateFields(ctx, t, task.ChangedFields(t, vals))
	if err != nil {
		return a.storeFail("task set", err)
	}
	a.warnPaths(ctx, "task set", w, fieldValues(w.wf.Fields, rep["--field"]), false)
	return a.printTask(ctx, "task set", w, after, *asJSON)
}

func (a *app) taskCount(ctx context.Context, args []string) int {
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "task count", args)
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 2 {
		return a.fail("task count", "usage: rig task count <task> <counter> [--actor <name>] [--once <k>] [--json] [--repo <dir>]")
	}
	if err := actorOK(); err != nil {
		return a.fail("task count", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("task count", "%v", err)
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail("task count", err)
	}
	counter := pos[1]
	if !slices.Contains(w.wf.Counters, counter) {
		return a.failUsage("task count", "%q is not a counter of workflow %s", counter, w.wf.Name)
	}
	ev, err := store.NewEvent(store.KindCount, store.CountData{Counter: counter, By: 1})
	if err != nil {
		return a.storeFail("task count", err)
	}
	after, err := w.st.Update(ctx, t.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		if err := w.wf.SpendAllowed(cur, counter); err != nil {
			return nil, err
		}
		return []store.Event{ev}, nil
	})
	if err != nil {
		return a.spendFail("task count", t.Slug, err)
	}
	value := after.Counters[counter]
	if *asJSON {
		return a.printJSON(struct {
			Task    string `json:"task"`
			Counter string `json:"counter"`
			Value   int    `json:"value"`
		}{after.Short, counter, value})
	}
	_, _ = fmt.Fprintf(a.stdout, "%s  %s  %d\n", taskName(after.Slug, after.Short), counter, value)
	return 0
}

func (a *app) taskIs(ctx context.Context, args []string) int {
	fs := newFlags()
	repo := fs.str("--repo")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 2 {
		return a.fail("task is", "usage: rig task is <task> <state> [--repo <dir>]")
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail("task is", err)
	}
	v, err := w.view(ctx, t)
	if err != nil {
		return a.storeFail("task is", err)
	}
	if v.State != pos[1] {
		return 1
	}
	return 0
}

func (a *app) taskLog(ctx context.Context, args []string) int {
	fs := newFlags()
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail("task log", "usage: rig task log <task> [--json] [--repo <dir>]")
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail("task log", err)
	}
	evs, err := w.st.Events(ctx, t.ID)
	if err != nil {
		return a.storeFail("task log", err)
	}
	if evs == nil {
		evs = []store.Event{}
	}
	if *asJSON {
		return a.printJSON(evs)
	}
	for _, e := range evs {
		line := fmt.Sprintf("%d  %s  %s  %s  %s", e.Seq, e.Time.Format("2006-01-02T15:04:05Z07:00"), e.Actor, e.Kind, e.Data)
		if e.Kind == store.KindCount {
			var d store.CountData
			if json.Unmarshal(e.Data, &d) == nil && d.Reason != "" {
				line += "  reason: " + escapeControl(d.Reason)
			}
		}
		_, _ = fmt.Fprintln(a.stdout, line)
	}
	return 0
}

// renderValue is a field value as the show page writes it, and the edit file
// for types other than list and paths: a list as comma-separated items, or as
// JSON when an item would not survive that.
func renderValue(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		items := make([]string, len(x))
		for i, e := range x {
			items[i] = fmt.Sprint(e)
		}
		return renderList(items)
	case []string:
		return renderList(x)
	case float64:
		if x == float64(int(x)) {
			return strconv.Itoa(int(x))
		}
	}
	return fmt.Sprint(v)
}

func renderList(items []string) string {
	for _, s := range items {
		if strings.Contains(s, ",") || strings.HasPrefix(strings.TrimSpace(s), "[") || s != strings.TrimSpace(s) {
			b, _ := json.Marshal(items)
			return string(b)
		}
	}
	return strings.Join(items, ", ")
}

// hasTerminal reports whether rig is attached to a terminal on both ends.
func (a *app) hasTerminal() bool {
	if a.getenv(envEditorNoTTY) == "1" {
		return true
	}
	out, ok := a.stdout.(*os.File)
	if !ok {
		return false
	}
	char := func(f *os.File) bool {
		fi, err := f.Stat()
		return err == nil && fi.Mode()&os.ModeCharDevice != 0
	}
	return char(os.Stdin) && char(out)
}

// editorArgv is $VISUAL, else $EDITOR, split on spaces: no shell is run.
func (a *app) editorArgv() []string {
	if v := strings.Fields(a.getenv("VISUAL")); len(v) > 0 {
		return v
	}
	return strings.Fields(a.getenv("EDITOR"))
}

func (a *app) taskEdit(ctx context.Context, args []string) int {
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "task edit", args)
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail("task edit", "usage: rig task edit <task> [--actor <name>] [--once <k>] [--json] [--repo <dir>]")
	}
	if err := actorOK(); err != nil {
		return a.fail("task edit", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("task edit", "%v", err)
	}
	editor := a.editorArgv()
	if len(editor) == 0 {
		return a.fail("task edit", "set $VISUAL or $EDITOR")
	}
	if !a.hasTerminal() {
		return a.fail("task edit", "needs a terminal for the editor")
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail("task edit", err)
	}
	f, err := os.CreateTemp("", "rig-task-*.md")
	if err != nil {
		return a.fail("task edit", "%v", err)
	}
	path := f.Name()
	_, werr := f.WriteString(editFile(w.wf, t))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(path)
		return a.fail("task edit", "write %s: %v", path, werr)
	}
	kept := func(format string, v ...any) int {
		return a.fail("task edit", "%s; nothing written, your copy is at %s", fmt.Sprintf(format, v...), path)
	}
	code, err := proc.Interactive(ctx, proc.Options{Dir: w.dir}, editor[0], append(editor[1:], path)...)
	if err != nil {
		return kept("run %s: %v", editor[0], err)
	}
	if code != 0 {
		return kept("%s exited %d", editor[0], code)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return kept("%v", err)
	}
	changed, plain, err := task.ParseEditPlain(w.wf, t, string(b), renderValue)
	if err != nil {
		return kept("the file does not parse: %v", err)
	}
	after, err := w.updateFields(ctx, t, changed)
	if err != nil {
		var r *refusal
		if errors.As(err, &r) {
			_, _ = fmt.Fprintf(a.stderr, "rig task edit: %s; nothing written, your copy is at %s\n", r.reason, path)
			return 1
		}
		return kept("%v", err)
	}
	_ = os.Remove(path)
	a.warnPaths(ctx, "task edit", w, editValues(plain), true)
	return a.printTask(ctx, "task edit", w, after, *asJSON)
}

// newRefusal makes the *refusal that internal/task's refused changes become.
func newRefusal(reason string) error { return &refusal{reason: reason} }

func fieldEvents(changes map[string]any) ([]store.Event, error) { return task.FieldEvents(changes) }

func currentValue(t store.Task, name string) any { return task.CurrentValue(t, name) }

func sameValue(a, b any) bool { return task.SameValue(a, b) }

func (w *work) updateFields(ctx context.Context, t store.Task, changed map[string]any) (store.Task, error) {
	return task.UpdateFields(ctx, w.st, newRefusal, t, changed)
}

func editFile(wf *workflow.Workflow, t store.Task) string { return task.EditFile(wf, t, renderValue) }
