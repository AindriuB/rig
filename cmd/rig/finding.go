package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/head"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
	"github.com/AindriuB/rig/internal/workflow"
)

// takeRepeated takes the repeatable string flags in repeated out of args
// (`--name value` and `--name=value`) and returns what is left, with their
// values in order. The flags in others take a value too: it is kept as it
// is and never read as a flag, so a value that looks like a repeated flag is
// not mistaken for one.
func takeRepeated(args, repeated, others []string) (rest []string, vals map[string][]string, err error) {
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

// checkShaFormat refuses a --sha that is not a full lowercase hex object id.
func (a *app) checkShaFormat(cmd, sha string) int {
	if sha == "" {
		return 0
	}
	if !task.FullCommitID(sha) {
		return a.failUsage(cmd, "--sha must be the full commit id (40 or 64 lowercase hex characters), not %s", sha)
	}
	return 0
}

// checkShaCommit refuses a well-formed sha that is not a commit here.
func (a *app) checkShaCommit(ctx context.Context, cmd string, w *work, sha string) (int, bool) {
	if sha == "" {
		return 0, true
	}
	ok, err := w.repo.HasCommit(ctx, sha)
	if err == nil && !ok {
		err = &refusal{reason: fmt.Sprintf("--sha %s is not a commit in this repository", sha), code: errcode.ShaUnknown}
	}
	if err != nil {
		return a.storeFail(cmd, err), false
	}
	return 0, true
}

// staleness judges recorded shas against branch heads, reading each task's
// head once.
type staleness struct {
	w     *work
	heads map[string]string
}

// of returns the status of sha recorded on the task, or nil for no sha.
func (s *staleness) of(ctx context.Context, taskRef, sha string) (*head.Status, error) {
	if sha == "" {
		return nil, nil
	}
	h, seen := s.heads[taskRef]
	if !seen && taskRef != "" {
		t, err := s.w.st.Task(ctx, taskRef)
		if err != nil {
			return nil, err
		}
		if h, err = s.w.head(ctx, t); err != nil {
			return nil, err
		}
	}
	if s.heads == nil {
		s.heads = map[string]string{}
	}
	s.heads[taskRef] = h
	st, err := head.Resolve(ctx, s.w.repo, sha, h)
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// staleSuffix is the end of a text line for a stale item.
func staleSuffix(st *head.Status) string {
	if st == nil || !st.Stale {
		return ""
	}
	return "  stale: " + st.Reason
}

// findingAdded is the --json shape of `rig finding add`.
type findingAdded struct {
	Finding   store.Finding `json:"finding"`
	Duplicate bool          `json:"duplicate"`
}

const findingUsage = `usage: rig finding add <task> --severity <sev> --summary <text> [--path <p[:line]>] [--key <k>] [--field <name>=<value>]... [--sha <sha>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
       rig finding list <task> [--status <s>]... [--blocking] [--json] [--repo <dir>]
       rig finding set <task> <finding> --status <s> [--sha <sha>] [--reason <text>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]`

// finding implements `rig finding add|list|set`.
func (a *app) finding(ctx context.Context, args []string) int {
	if len(args) > 0 {
		ctx = withCmd(ctx, "finding "+args[0])
	}
	if len(args) == 0 {
		return a.groupHelp("finding", "")
	}
	switch args[0] {
	case "add":
		return a.findingAdd(ctx, args[1:])
	case "list":
		return a.findingList(ctx, args[1:])
	case "set":
		return a.findingSet(ctx, args[1:])
	}
	return a.groupHelp("finding", args[0])
}

func (a *app) findingAdd(ctx context.Context, args []string) int {
	orig := args
	args, rep, err := takeRepeated(args, []string{"--field"}, []string{"--severity", "--summary", "--path", "--key", "--sha", "--repo"})
	if err != nil {
		return a.fail("finding add", "%v", err)
	}
	fieldArgs := rep["--field"]
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "finding add", orig)
	repoFlag, jsonOut := fs.str("--repo"), fs.boolean("--json")
	sev, summary, path, key := fs.str("--severity"), fs.str("--summary"), fs.str("--path"), fs.str("--key")
	sha := fs.str("--sha")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 || *sev == "" || strings.TrimSpace(*summary) == "" {
		return a.fail("finding add", "%s", findingUsage)
	}
	if err := actorOK(); err != nil {
		return a.fail("finding add", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("finding add", "%v", err)
	}
	if code := a.checkShaFormat("finding add", *sha); code != 0 {
		return code
	}
	w, err := a.openWork(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("finding add", err)
	}
	if code, ok := a.checkShaCommit(ctx, "finding add", w, *sha); !ok {
		return code
	}
	if err := w.checkOnce(ctx, pos[0]); err != nil {
		return a.storeFail("finding add", err)
	}
	if !slices.Contains(w.wf.Findings.Severities, *sev) {
		return a.failUsage("finding add", "severity %q is not one of %s", *sev, strings.Join(w.wf.Findings.Severities, ", "))
	}
	var fields map[string]any
	for _, kv := range fieldArgs {
		name, raw, ok := strings.Cut(kv, "=")
		def, known := w.wf.Findings.Fields[name]
		if !ok || !known {
			return a.failUsage("finding add", "%q: want <name>=<value> for a finding field of %s", kv, w.wf.Name)
		}
		v, err := workflow.ParseFieldValue(def, raw)
		if err != nil {
			return a.failUsage("finding add", "field %s: %v", name, err)
		}
		if fields == nil {
			fields = map[string]any{}
		}
		// A repeated list field appends; any other keeps its last value.
		if prev, ok := fields[name].([]string); ok {
			if next, ok := v.([]string); ok {
				v = append(append([]string{}, prev...), next...)
			}
		}
		fields[name] = v
	}
	if *key == "" {
		*key = store.DefaultKey(*sev, *path, *summary)
	}
	data := store.FindingData{Severity: *sev, Key: *key, Summary: *summary, Path: *path, Fields: fields, Sha: *sha}

	var dup *store.Finding
	var newID string
	task, err := w.st.Update(ctx, pos[0], func(_ store.Task, cur []store.Finding) ([]store.Event, error) {
		dup = nil
		if f, ok := store.FindOpenByKey(cur, *key); ok {
			dup = &f
			return nil, nil
		}
		// The id is chosen here so the finding can be found again by it,
		// whatever its status or key become before the read-back.
		d := data
		d.ID = store.NewULID(time.Now())
		newID = d.ID
		ev, err := store.NewEvent(store.KindFinding, d)
		return []store.Event{ev}, err
	})
	if err != nil {
		return a.storeFail("finding add", err)
	}
	var out store.Finding
	if dup != nil {
		out = *dup
	} else {
		all, err := w.st.Findings(ctx, task.ID)
		if err != nil {
			return a.storeFail("finding add", err)
		}
		i := slices.IndexFunc(all, func(f store.Finding) bool { return f.ID == newID })
		if i < 0 {
			return a.fail("finding add", "the new finding is missing from the store")
		}
		out = all[i]
		a.warnPaths(ctx, "finding add", w, fieldValues(w.wf.Findings.Fields, fieldArgs), false)
	}
	if *jsonOut {
		return a.printJSON(findingAdded{Finding: out, Duplicate: dup != nil})
	}
	if dup != nil {
		_, _ = fmt.Fprintf(a.stdout, "%s already open on %s\n%s", findingName(out.Summary, out.Short), taskName(task.Slug, task.Short), findingFull(out.Summary))
	} else {
		_, _ = fmt.Fprintf(a.stdout, "%s %s on %s\n%s", findingName(out.Summary, out.Short), out.Severity, taskName(task.Slug, task.Short), findingFull(out.Summary))
	}
	return 0
}

func (a *app) findingList(ctx context.Context, args []string) int {
	args, rep, err := takeRepeated(args, []string{"--status"}, []string{"--repo"})
	if err != nil {
		return a.fail("finding list", "%v", err)
	}
	statuses := rep["--status"]
	fs := newFlags()
	repoFlag, jsonOut, blocking := fs.str("--repo"), fs.boolean("--json"), fs.boolean("--blocking")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail("finding list", "%s", findingUsage)
	}
	if len(statuses) == 0 {
		statuses = []string{store.StatusOpen}
	}
	for _, s := range statuses {
		if !validFindingStatus(s) {
			return a.failUsage("finding list", "status %q is not one of open, fixed, wontfix, deferred", s)
		}
	}
	w, err := a.openWork(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("finding list", err)
	}
	all, err := w.st.Findings(ctx, pos[0])
	if err != nil {
		return a.storeFail("finding list", err)
	}
	out := []store.Finding{}
	for _, f := range all {
		if !slices.Contains(statuses, f.Status) {
			continue
		}
		if *blocking && (f.Status != store.StatusOpen || !w.wf.Blocking(f.Severity)) {
			continue
		}
		out = append(out, f)
	}
	sevs := w.wf.Findings.Severities
	rank := func(f store.Finding) int {
		if i := slices.Index(sevs, f.Severity); i >= 0 {
			return i
		}
		return len(sevs)
	}
	slices.SortStableFunc(out, func(x, y store.Finding) int {
		bx, by := w.wf.Blocking(x.Severity), w.wf.Blocking(y.Severity)
		switch {
		case bx != by && bx:
			return -1
		case bx != by:
			return 1
		case rank(x) != rank(y):
			return rank(x) - rank(y)
		case !x.Created.Equal(y.Created):
			if x.Created.Before(y.Created) {
				return -1
			}
			return 1
		}
		return strings.Compare(x.ID, y.ID)
	})
	type listed struct {
		store.Finding
		Stale       *bool  `json:"stale,omitempty"`
		StaleReason string `json:"staleReason,omitempty"`
	}
	sl := staleness{w: w}
	rows := make([]listed, 0, len(out))
	sts := make([]*head.Status, len(out))
	for i, f := range out {
		st, err := sl.of(ctx, f.Task, f.Sha)
		if err != nil {
			return a.storeFail("finding list", err)
		}
		sts[i] = st
		row := listed{Finding: f}
		if st != nil {
			row.Stale, row.StaleReason = &st.Stale, st.Reason
		}
		rows = append(rows, row)
	}
	if *jsonOut {
		return a.printJSON(rows)
	}
	for i, f := range out {
		p := ""
		if f.Path != "" {
			p = "  " + f.Path
		}
		_, _ = fmt.Fprintf(a.stdout, "%s  %s  %s%s%s\n%s%s", findingName(f.Summary, f.Short), f.Severity, f.Status, p, staleSuffix(sts[i]), findingFull(f.Summary), resolutionText(f.Resolution))
	}
	return 0
}

// resolutionParts says which commit is claimed to fix a finding, who closed it
// and who added to that.
func resolutionParts(r *store.Resolution) []string {
	var parts []string
	if r.Sha != "" {
		parts = append(parts, "claimed at "+short(r.Sha))
	}
	parts = append(parts, "closed by "+r.Actor)
	if r.Amended != nil {
		parts = append(parts, "amended by "+r.Amended.Actor)
	}
	return parts
}

// resolutionText is the lines under a finding in text, or "" with no resolution.
func resolutionText(r *store.Resolution) string {
	if r == nil {
		return ""
	}
	s := "    " + strings.Join(resolutionParts(r), "  ") + "\n"
	if reason := strings.TrimSpace(r.Reason); reason != "" {
		s += "    reason: " + reason + "\n"
	}
	return s
}

func validFindingStatus(s string) bool {
	switch s {
	case store.StatusOpen, store.StatusFixed, store.StatusWontfix, store.StatusDeferred:
		return true
	}
	return false
}

func (a *app) findingSet(ctx context.Context, args []string) int {
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "finding set", args)
	repoFlag, jsonOut, status := fs.str("--repo"), fs.boolean("--json"), fs.str("--status")
	sha, reason := fs.str("--sha"), fs.str("--reason")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 2 || *status == "" {
		return a.fail("finding set", "%s", findingUsage)
	}
	if err := actorOK(); err != nil {
		return a.fail("finding set", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("finding set", "%v", err)
	}
	if !validFindingStatus(*status) {
		return a.failUsage("finding set", "status %q is not one of open, fixed, wontfix, deferred", *status)
	}
	hasSha, hasReason := slices.Contains(fs.given, "--sha"), slices.Contains(fs.given, "--reason")
	if *status == store.StatusOpen && (hasSha || hasReason) {
		return a.failUsage("finding set", "--sha and --reason say how a finding was closed: not with --status open")
	}
	if hasSha && *sha == "" {
		return a.failUsage("finding set", "--sha must not be empty")
	}
	if hasReason && strings.TrimSpace(*reason) == "" {
		return a.failUsage("finding set", "--reason must not be blank")
	}
	if code := a.checkShaFormat("finding set", *sha); code != 0 {
		return code
	}
	w, err := a.openWork(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("finding set", err)
	}
	if code, ok := a.checkShaCommit(ctx, "finding set", w, *sha); !ok {
		return code
	}
	if err := w.checkOnce(ctx, pos[0]); err != nil {
		return a.storeFail("finding set", err)
	}
	var id string
	task, err := w.st.Update(ctx, pos[0], func(_ store.Task, cur []store.Finding) ([]store.Event, error) {
		id = ""
		i := slices.IndexFunc(cur, func(f store.Finding) bool { return f.ID == pos[1] || f.Short == pos[1] })
		if i < 0 {
			return nil, errcode.New(errcode.UnknownFinding, fmt.Errorf("finding %q: %w", pos[1], store.ErrNotFound))
		}
		id = cur[i].ID
		d := store.FindingStatusData{Finding: id, Status: *status, Sha: *sha, Reason: *reason}
		if cur[i].Status == *status {
			// Only what differs is added, to the current close.
			var stored store.Resolution
			if r := cur[i].Resolution; r != nil {
				stored = *r
			}
			if d.Sha == stored.Sha {
				d.Sha = ""
			}
			if d.Reason == stored.Reason {
				d.Reason = ""
			}
			if d.Sha == "" && d.Reason == "" {
				return nil, nil
			}
			d.Amends = cur[i].Closing.IDs[0]
		}
		ev, err := store.NewEvent(store.KindFindingStatus, d)
		return []store.Event{ev}, err
	})
	if err != nil {
		return a.storeFail("finding set", err)
	}
	all, err := w.st.Findings(ctx, task.ID)
	if err != nil {
		return a.storeFail("finding set", err)
	}
	i := slices.IndexFunc(all, func(f store.Finding) bool { return f.ID == id })
	if i < 0 {
		return a.fail("finding set", "finding %q is missing from the store", pos[1])
	}
	if *jsonOut {
		return a.printJSON(all[i])
	}
	_, _ = fmt.Fprintf(a.stdout, "%s is %s\n", findingName(all[i].Summary, all[i].Short), all[i].Status)
	return 0
}
