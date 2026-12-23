package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/forge/forgetest"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/tracker/trackertest"
)

// reportWorkflow maps doing, review and done to tracker statuses; todo has no
// entry.
func reportWorkflow(t *testing.T) string {
	t.Helper()
	wf := `{
  "name": "rw", "version": 3, "initial": "todo",
  "states": {
    "todo":   { "action": "start" },
    "doing":  { "action": "review" },
    "review": { "action": "merge" },
    "done":   { "final": true }
  },
  "transitions": [
    { "from": "todo", "to": "doing" },
    { "from": "doing", "to": "review", "takes": "pr" },
    { "from": "review", "to": "done" }
  ],
  "findings": { "severities": ["P1"] },
  "counters": ["rounds"],
  "tracker": { "report": { "status": { "doing": "In Progress", "review": "In Review", "done": "Done" } } }
}`
	path := filepath.Join(t.TempDir(), "rw.json")
	if err := os.WriteFile(path, []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// reportRec records every write attempt that reaches the tracker, in order,
// whether or not the fake takes it.
type reportRec struct {
	tracker.Tracker
	log        []string
	commentErr error
	shoutTo    bool   // report the reached status in upper case
	reachedAs  string // when set, the status SetStatus reports reaching
	capsErr    error  // when set, Capabilities fails with it
}

func (r *reportRec) Capabilities(ctx context.Context) (tracker.Caps, error) {
	if r.capsErr != nil {
		return tracker.Caps{}, r.capsErr
	}
	return r.Tracker.Capabilities(ctx)
}

func (r *reportRec) SetStatus(ctx context.Context, key, status string) (tracker.StatusResult, error) {
	r.log = append(r.log, "status "+status)
	res, err := r.Tracker.SetStatus(ctx, key, status)
	if r.reachedAs != "" {
		res.To = r.reachedAs
	}
	if r.shoutTo {
		res.To = strings.ToUpper(res.To)
	}
	return res, err
}

func (r *reportRec) Comment(ctx context.Context, key string, c tracker.Comment) (tracker.CommentResult, error) {
	r.log = append(r.log, "comment")
	if r.commentErr != nil {
		return tracker.CommentResult{}, r.commentErr
	}
	return r.Tracker.Comment(ctx, key, c)
}

type reportEnv struct {
	*trkEnv
	fk   *trackertest.Tracker
	rec  *reportRec
	task string // the linked task's short id
	prs  *forgetest.Forge
}

func newReportEnv(t *testing.T, caps tracker.Caps, statuses ...string) *reportEnv {
	t.Helper()
	e := &reportEnv{trkEnv: newTrkEnv(t, ghCfg())}
	e.envVars["RIG_WORKFLOW"] = reportWorkflow(t)
	e.fk = trackertest.New(caps, []tracker.Issue{issue("12", "Twelve")}, statuses)
	e.rec = &reportRec{Tracker: e.fk}
	e.tr = e.rec
	e.prs = &forgetest.Forge{PRs: []forge.PullRequest{{Number: 5, URL: "https://forge.example/acme/rig/pull/5"}}}
	e.a.forge = func(context.Context, string) (forge.Forge, error) { return e.prs, nil }
	var v struct{ Short string }
	if code := e.json(&v, "task", "new", "--from", "12"); code != 0 {
		t.Fatalf("task new --from: %d %s", code, e.err.String())
	}
	e.task = v.Short
	e.rec.log = nil
	return e
}

var reportCaps = tracker.Caps{Comment: true, SetStatus: true}

func (e *reportEnv) mustRun(args ...string) {
	e.t.Helper()
	if code := e.run(args...); code != 0 {
		e.t.Fatalf("%v: exit %d: %s", args, code, e.err.String())
	}
}

// reports returns the task's tracker-report events.
func (e *reportEnv) reports() []store.Event {
	e.t.Helper()
	var out []store.Event
	for _, evs := range e.eventsByTask() {
		for _, ev := range evs {
			if ev.Kind == store.KindTrackerReport {
				out = append(out, ev)
			}
		}
	}
	return out
}

type reportJSON struct {
	Task, Key string
	Status    *struct{ From, To string }
	Comment   *struct{ Kind, ID, Body string }
	Skipped   bool
	DryRun    bool
	Warnings  []string
}

var statuses3 = []string{"In Progress", "In Review", "Done"}

// AC1: a real run sends the status, then the comment, to the tracker, writes
// one tracker-report event, and prints the documented JSON.
func TestReportSendsStatusThenComment(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if want := []string{"status In Progress", "comment"}; !slices.Equal(e.rec.log, want) {
		t.Fatalf("calls %v, want %v", e.rec.log, want)
	}
	wantBody := "rig: task " + e.task + " is now in state doing."
	if len(e.fk.Comments) != 1 || e.fk.Comments[0].Key != "12" || e.fk.Comments[0].Comment.Body != wantBody {
		t.Fatalf("comments %+v", e.fk.Comments)
	}
	if out.Task != e.task || out.Key != "12" || out.Status == nil || out.Status.To != "In Progress" || out.Status.From != "Open" ||
		out.Comment == nil || out.Comment.Kind != "state" || out.Comment.ID != "1" || out.Skipped {
		t.Fatalf("json %+v", out)
	}
	evs := e.reports()
	if len(evs) != 1 {
		t.Fatalf("%d tracker-report events, want 1", len(evs))
	}
	var d store.TrackerReportData
	if err := json.Unmarshal(evs[0].Data, &d); err != nil {
		t.Fatal(err)
	}
	if d.Kind != "github" || d.Key != "12" || d.Status == nil || d.Status.To != "In Progress" ||
		d.Comment == nil || d.Comment.ID != "1" || d.Comment.Digest != digest(wantBody) || d.At.IsZero() {
		t.Fatalf("event %+v", d)
	}
	if strings.Contains(string(evs[0].Data), wantBody) {
		t.Fatal("the event stores the comment body")
	}
}

// AC2: a repeat is skipped with nothing sent and no event; a changed comment
// body sends only the comment; a changed state sends both.
func TestReportRepeatIsSkipped(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("tracker", "report", e.task, "--status", "--comment", "summary")
	if len(e.rec.log) != 2 || len(e.reports()) != 1 {
		t.Fatalf("setup: %v, %d events", e.rec.log, len(e.reports()))
	}

	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task, "--status", "--comment", "summary"); code != 0 {
		t.Fatalf("repeat: exit %d: %s", code, e.err.String())
	}
	if !out.Skipped || out.Status != nil || out.Comment != nil || len(e.rec.log) != 2 || len(e.reports()) != 1 {
		t.Fatalf("repeat not skipped: %+v calls %v events %d", out, e.rec.log, len(e.reports()))
	}
	if code := e.run("tracker", "report", e.task, "--status", "--comment", "summary"); code != 0 || !strings.Contains(e.out.String(), "skipped") {
		t.Fatalf("text: exit %d %q", code, e.out.String())
	}

	// The summary now differs (a counter); the status is unchanged.
	e.mustRun("task", "count", e.task, "rounds")
	e.rec.log = nil
	out = reportJSON{}
	if code := e.json(&out, "tracker", "report", e.task, "--status", "--comment", "summary"); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if !slices.Equal(e.rec.log, []string{"comment"}) || out.Status != nil || out.Comment == nil || len(e.reports()) != 2 {
		t.Fatalf("changed body: %+v calls %v events %d", out, e.rec.log, len(e.reports()))
	}
	if b := e.fk.Comments[len(e.fk.Comments)-1].Comment.Body; !strings.Contains(b, "Counters: rounds=1") {
		t.Fatalf("summary body %q", b)
	}

	// A new state changes both parts.
	e.mustRun("task", "move", e.task, "review", "--pr", "5")
	e.rec.log = nil
	e.mustRun("tracker", "report", e.task)
	if !slices.Equal(e.rec.log, []string{"status In Review", "comment"}) {
		t.Fatalf("changed state: %v", e.rec.log)
	}
}

// AC3: a state with no report.status entry, a tracker with no such transition
// and --comment pr with no pull request are exit 1; nothing is sent and no
// event is written.
func TestReportRefusals(t *testing.T) {
	t.Run("no mapping", func(t *testing.T) {
		e := newReportEnv(t, reportCaps, statuses3...)
		if code := e.run("tracker", "report", e.task); code != 1 || !strings.Contains(e.err.String(), "report.status") {
			t.Fatalf("exit %d: %s", code, e.err.String())
		}
		if len(e.rec.log) != 0 || len(e.reports()) != 0 {
			t.Fatalf("calls %v, events %d", e.rec.log, len(e.reports()))
		}
	})
	t.Run("no transition", func(t *testing.T) {
		e := newReportEnv(t, reportCaps, "Done") // no "In Progress"
		e.mustRun("task", "move", e.task, "doing")
		if code := e.run("tracker", "report", e.task); code != 1 || !strings.Contains(e.err.String(), "no transition") {
			t.Fatalf("exit %d: %s", code, e.err.String())
		}
		if len(e.fk.Comments) != 0 || len(e.fk.StatusCalls) != 0 || slices.Contains(e.rec.log, "comment") || len(e.reports()) != 0 {
			t.Fatalf("calls %v, events %d", e.rec.log, len(e.reports()))
		}
	})
	t.Run("no pull request", func(t *testing.T) {
		e := newReportEnv(t, reportCaps, statuses3...)
		e.mustRun("task", "move", e.task, "doing")
		if code := e.run("tracker", "report", e.task, "--status", "--comment", "pr"); code != 1 || !strings.Contains(e.err.String(), "no pull request") {
			t.Fatalf("exit %d: %s", code, e.err.String())
		}
		if len(e.rec.log) != 0 || len(e.reports()) != 0 {
			t.Fatalf("calls %v, events %d", e.rec.log, len(e.reports()))
		}
	})
}

// --comment pr sends the pull request's URL.
func TestReportCommentPR(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("task", "move", e.task, "review", "--pr", "5")
	e.mustRun("tracker", "report", e.task, "--comment", "pr")
	if len(e.fk.Comments) != 1 || !strings.Contains(e.fk.Comments[0].Comment.Body, "https://forge.example/acme/rig/pull/5") || len(e.fk.StatusCalls) != 0 {
		t.Fatalf("comments %+v status %+v", e.fk.Comments, e.fk.StatusCalls)
	}
}

// AC4: --dry-run prints what the next real run sends, byte for byte, and
// makes no tracker call and writes no event.
func TestReportDryRunMatchesRealRun(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("finding", "add", e.task, "--severity", "P1", "--summary", "null deref")
	e.mustRun("note", "add", e.task, "--kind", "decision", "--text", "use a map")

	e.mustRun("tracker", "report", e.task, "--comment", "summary", "--status", "--include", "findings", "--include", "notes", "--dry-run")
	dry := e.out.String()
	if len(e.rec.log) != 0 || len(e.reports()) != 0 {
		t.Fatalf("dry run: calls %v, events %d", e.rec.log, len(e.reports()))
	}

	e.mustRun("tracker", "report", e.task, "--comment", "summary", "--status", "--include", "findings", "--include", "notes")
	if len(e.fk.Comments) != 1 || len(e.fk.StatusCalls) != 1 {
		t.Fatalf("real run: comments %d status %d", len(e.fk.Comments), len(e.fk.StatusCalls))
	}
	want := e.task + "  12  dry run, nothing sent\nstatus: " + e.fk.StatusCalls[0].Status +
		"\ncomment (summary):\n" + e.fk.Comments[0].Comment.Body + "\n"
	if dry != want {
		t.Fatalf("dry run output\n%q\nwant\n%q", dry, want)
	}

	// A dry run after the real one applies the skip rules.
	if e.mustRun("tracker", "report", e.task, "--comment", "summary", "--status", "--include", "findings", "--include", "notes", "--dry-run"); !strings.Contains(e.out.String(), "skipped") {
		t.Fatalf("dry run after real: %q", e.out.String())
	}
}

// AC5: findings and notes are in the comment only with --include, and the
// task's title, body and fields never are.
func TestReportIncludeAndNothingElse(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("finding", "add", e.task, "--severity", "P1", "--summary", "null deref")
	e.mustRun("finding", "add", e.task, "--severity", "P1", "--summary", "fixed already")
	var fs []struct{ Short, Summary string }
	if code := e.json(&fs, "finding", "list", e.task); code != 0 {
		t.Fatalf("finding list: %d %s", code, e.err.String())
	}
	for _, f := range fs {
		if f.Summary == "fixed already" {
			e.mustRun("finding", "set", e.task, f.Short, "--status", "fixed")
		}
	}
	e.mustRun("note", "add", e.task, "--kind", "decision", "--text", "use a map")

	last := func() string { return e.fk.Comments[len(e.fk.Comments)-1].Comment.Body }
	e.mustRun("tracker", "report", e.task, "--comment", "summary")
	plain := last()
	for _, s := range []string{"null deref", "use a map", "Twelve", "about Twelve"} {
		if strings.Contains(plain, s) {
			t.Fatalf("body has %q without --include or at all: %q", s, plain)
		}
	}
	e.mustRun("tracker", "report", e.task, "--comment", "summary", "--include", "findings")
	if b := last(); !strings.Contains(b, "null deref") || strings.Contains(b, "fixed already") || strings.Contains(b, "use a map") ||
		!strings.Contains(b, "P1") {
		t.Fatalf("--include findings: %q", b)
	}
	e.mustRun("tracker", "report", e.task, "--comment", "summary", "--include", "notes")
	if b := last(); !strings.Contains(b, "decision: use a map") || strings.Contains(b, "null deref") {
		t.Fatalf("--include notes: %q", b)
	}
	e.mustRun("tracker", "report", e.task, "--comment", "state", "--include", "findings", "--include", "notes")
	for _, c := range e.fk.Comments {
		for _, s := range []string{"Twelve", "about Twelve", "fixed already"} {
			if strings.Contains(c.Comment.Body, s) {
				t.Fatalf("body has %q: %q", s, c.Comment.Body)
			}
		}
	}
}

// AC6: --actor and --role stamp the event; a tracker that cannot set a
// status gives a warning and the comment is still sent.
func TestReportActorAndUnsupportedStatus(t *testing.T) {
	for _, flag := range []string{"--actor", "--role"} {
		e := newReportEnv(t, reportCaps, statuses3...)
		e.mustRun("task", "move", e.task, "doing")
		e.mustRun("tracker", "report", e.task, flag, "flag-actor")
		evs := e.reports()
		if len(evs) != 1 || evs[0].Actor != "flag-actor" {
			t.Fatalf("%s: %+v", flag, evs)
		}
	}

	e := newReportEnv(t, tracker.Caps{Comment: true}, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if len(out.Warnings) != 1 || out.Status != nil || out.Comment == nil || len(e.fk.Comments) != 1 {
		t.Fatalf("%+v comments %d", out, len(e.fk.Comments))
	}
	evs := e.reports()
	if len(evs) != 1 || strings.Contains(string(evs[0].Data), `"status"`) {
		t.Fatalf("event %+v", evs)
	}
}

// A comment that fails after the status went through records the status and
// exits 2; the next run sends only the comment.
func TestReportCommentFailureRecordsStatus(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.rec.commentErr = errors.New("boom")
	if code := e.run("tracker", "report", e.task); code != 2 || !strings.Contains(e.err.String(), "boom") {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	evs := e.reports()
	if len(evs) != 1 || !strings.Contains(string(evs[0].Data), `"status"`) || strings.Contains(string(evs[0].Data), `"comment"`) {
		t.Fatalf("events %+v", evs)
	}
	e.rec.commentErr = nil
	e.rec.log = nil
	e.mustRun("tracker", "report", e.task)
	if !slices.Equal(e.rec.log, []string{"comment"}) {
		t.Fatalf("retry sent %v", e.rec.log)
	}
}

// A local tracker is exit 2, as for the other tracker commands; so is a task
// that is not linked, and a bad flag.
func TestReportUsageErrors(t *testing.T) {
	e := newTrkEnv(t, nil)
	e.envVars["RIG_WORKFLOW"] = reportWorkflow(t)
	if code := e.run("tracker", "report", "x"); code != 2 || !strings.Contains(e.err.String(), "no tracker") {
		t.Fatalf("local: exit %d: %s", code, e.err.String())
	}

	r := newReportEnv(t, reportCaps, statuses3...)
	r.mustRun("task", "new", "--slug", "plain", "--title", "Plain")
	for _, args := range [][]string{
		{"tracker", "report", "plain"},
		{"tracker", "report"},
		{"tracker", "report", r.task, "--comment", "bogus"},
		{"tracker", "report", r.task, "--include", "bogus"},
		{"tracker", "report", r.task, "--status", "--include", "notes"},
	} {
		if code := r.run(args...); code != 2 {
			t.Fatalf("%v: exit %d: %s", args, code, r.err.String())
		}
	}
	if len(r.rec.log) != 0 {
		t.Fatalf("calls %v", r.rec.log)
	}
}

// F1: a relink starts the skip history fresh, so the same report is sent again.
func TestReportRelinkResetsSkipHistory(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("tracker", "report", e.task)
	e.mustRun("task", "unlink", e.task)
	e.mustRun("task", "link", e.task, "12")
	e.rec.log = nil
	e.mustRun("tracker", "report", e.task)
	if !slices.Equal(e.rec.log, []string{"status In Progress", "comment"}) {
		t.Fatalf("after relink sent %v", e.rec.log)
	}
}

// F2: the status skip ignores case, against the recorded status and the
// requested one.
func TestReportStatusSkipIgnoresCase(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.rec.shoutTo = true
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("tracker", "report", e.task, "--status")
	e.rec.log = nil
	e.mustRun("tracker", "report", e.task, "--status")
	if len(e.rec.log) != 0 || len(e.reports()) != 1 {
		t.Fatalf("repeat sent %v, events %d", e.rec.log, len(e.reports()))
	}
}

// F3: the comment skip is per comment kind, so alternating kinds still skip a
// repeat of each.
func TestReportCommentSkipPerKind(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("tracker", "report", e.task, "--comment", "state")
	e.mustRun("tracker", "report", e.task, "--comment", "summary")
	e.rec.log = nil
	e.mustRun("tracker", "report", e.task, "--comment", "state")
	if len(e.rec.log) != 0 || len(e.reports()) != 2 {
		t.Fatalf("state repeat sent %v, events %d", e.rec.log, len(e.reports()))
	}
}

// F4: a dry run on a tracker that cannot set a status warns and prints no
// status line, as a real run does.
func TestReportDryRunUnsupportedStatus(t *testing.T) {
	e := newReportEnv(t, tracker.Caps{Comment: true}, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task, "--dry-run"); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if out.Status != nil || out.Comment == nil || len(out.Warnings) != 1 || len(e.rec.log) != 0 {
		t.Fatalf("%+v calls %v", out, e.rec.log)
	}
}

// A1: a dry run on a tracker that cannot comment warns and prints no comment.
func TestReportDryRunUnsupportedComment(t *testing.T) {
	e := newReportEnv(t, tracker.Caps{SetStatus: true}, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task, "--dry-run"); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if out.Comment != nil || out.Status == nil || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "comment") {
		t.Fatalf("%+v", out)
	}
}

// A2: the status part a tracker cannot set is dropped before the skip check,
// so a repeat whose comment is skipped reports skipped.
func TestReportUnsupportedStatusRepeatIsSkipped(t *testing.T) {
	e := newReportEnv(t, tracker.Caps{Comment: true}, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("tracker", "report", e.task)
	e.rec.log = nil
	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if !out.Skipped || len(e.rec.log) != 0 || len(e.reports()) != 1 {
		t.Fatalf("%+v calls %v events %d", out, e.rec.log, len(e.reports()))
	}
}

// A3: the requested status name is recorded as asked, and a repeat matching it
// is skipped though the tracker reached a differently named status.
func TestReportStatusSkipMatchesAsked(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.rec.reachedAs = "Reached Elsewhere"
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("tracker", "report", e.task, "--status")
	evs := e.reports()
	if len(evs) != 1 || !strings.Contains(string(evs[0].Data), `"asked":"In Progress"`) {
		t.Fatalf("events %+v", evs)
	}
	e.rec.log = nil
	e.mustRun("tracker", "report", e.task, "--status")
	if len(e.rec.log) != 0 || len(e.reports()) != 1 {
		t.Fatalf("repeat sent %v, events %d", e.rec.log, len(e.reports()))
	}
}

// A4: a dry run whose Capabilities call fails says so.
func TestReportDryRunCapabilitiesError(t *testing.T) {
	e := newReportEnv(t, reportCaps, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.rec.capsErr = errors.New("capabilities down")
	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task, "--dry-run"); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "capabilities down") {
		t.Fatalf("%+v", out)
	}
}

// A5: a forge that cannot give the pull request URL stops --comment pr with
// exit 2 and nothing sent; --comment summary sends without the line and warns.
func TestReportForgeFailure(t *testing.T) {
	t.Run("pr", func(t *testing.T) {
		e := newReportEnv(t, reportCaps, statuses3...)
		e.mustRun("task", "move", e.task, "doing")
		e.mustRun("task", "move", e.task, "review", "--pr", "5")
		e.prs.Err = errors.New("forge down")
		e.rec.log = nil
		if code := e.run("tracker", "report", e.task, "--comment", "pr"); code != 2 {
			t.Fatalf("exit %d: %s", code, e.err.String())
		}
		if len(e.rec.log) != 0 || len(e.reports()) != 0 {
			t.Fatalf("calls %v, events %d", e.rec.log, len(e.reports()))
		}
	})
	t.Run("summary", func(t *testing.T) {
		e := newReportEnv(t, reportCaps, statuses3...)
		e.mustRun("task", "move", e.task, "doing")
		e.mustRun("task", "move", e.task, "review", "--pr", "5")
		e.prs.Err = errors.New("forge down")
		var out reportJSON
		if code := e.json(&out, "tracker", "report", e.task, "--comment", "summary"); code != 0 {
			t.Fatalf("exit %d: %s", code, e.err.String())
		}
		if len(e.fk.Comments) != 1 || strings.Contains(e.fk.Comments[0].Comment.Body, "Pull request") || len(out.Warnings) != 1 {
			t.Fatalf("%+v warnings %v", e.fk.Comments, out.Warnings)
		}
	})
}

// R2: a pre-asked event records only `to`; the requested name matches it
// ignoring case and surrounding spaces.
func TestSameStatusIgnoresCaseAndSpaces(t *testing.T) {
	if !sameStatus(" In Progress ", "IN PROGRESS", "") {
		t.Fatal("case or spaces defeated the match against to")
	}
	if !sameStatus("In Progress", " in progress ", "") {
		t.Fatal("spaces in the recorded name defeated the match")
	}
	if sameStatus("In Review", "IN PROGRESS", "") {
		t.Fatal("a different status matched")
	}
}

// 051 item 1: a first-ever --status on a tracker that cannot set one is not
// "already reported": it exits 0 with the warning and skipped false.
func TestReportCapabilityOnlyEmptyIsNotSkipped(t *testing.T) {
	e := newReportEnv(t, tracker.Caps{Comment: true}, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task, "--status"); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if out.Skipped || len(out.Warnings) != 1 || len(e.rec.log) != 0 {
		t.Fatalf("%+v calls %v", out, e.rec.log)
	}
	e.out.Reset()
	e.mustRun("tracker", "report", e.task, "--status")
	if s := e.out.String(); strings.Contains(s, "skipped") || !strings.Contains(s, "warning: this tracker cannot set a status") {
		t.Fatalf("text: %q", s)
	}
}

// R3: a comment a tracker cannot send is dropped before the skip check, so a
// repeat whose status part is skipped reports skipped.
func TestReportUnsupportedCommentRepeatIsSkipped(t *testing.T) {
	e := newReportEnv(t, tracker.Caps{SetStatus: true}, statuses3...)
	e.mustRun("task", "move", e.task, "doing")
	e.mustRun("tracker", "report", e.task)
	e.rec.log = nil
	var out reportJSON
	if code := e.json(&out, "tracker", "report", e.task); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if !out.Skipped || len(e.rec.log) != 0 || len(e.reports()) != 1 {
		t.Fatalf("%+v calls %v events %d", out, e.rec.log, len(e.reports()))
	}
}

// AC1: --if-linked skips an unlinked task, and a repository with no tracker.
func TestReportIfLinkedSkips(t *testing.T) {
	r := newReportEnv(t, reportCaps, statuses3...)
	r.mustRun("task", "new", "--slug", "plain", "--title", "Plain")
	r.out.Reset()
	if code := r.run("tracker", "report", "plain", "--if-linked"); code != 0 || r.out.String() != "skipped: plain is not linked\n" {
		t.Fatalf("exit %d: %q %s", code, r.out.String(), r.err.String())
	}
	r.out.Reset()
	if code := r.run("tracker", "report", "plain", "--if-linked", "--json"); code != 0 || r.out.String() != "{\"skipReason\":\"not linked\"}\n" {
		t.Fatalf("json: exit %d: %q", code, r.out.String())
	}
	if len(r.rec.log) != 0 || len(r.reports()) != 0 {
		t.Fatalf("calls %v, reports %d", r.rec.log, len(r.reports()))
	}

	e := newTrkEnv(t, nil)
	e.envVars["RIG_WORKFLOW"] = reportWorkflow(t)
	if code := e.run("tracker", "report", "x", "--if-linked"); code != 0 || e.out.String() != "skipped: no tracker configured\n" {
		t.Fatalf("local: exit %d: %q %s", code, e.out.String(), e.err.String())
	}
	e.out.Reset()
	if code := e.run("tracker", "report", "x", "--if-linked", "--json"); code != 0 || e.out.String() != "{\"skipReason\":\"no tracker\"}\n" {
		t.Fatalf("local json: exit %d: %q", code, e.out.String())
	}
}

// AC2: on a linked task --if-linked changes nothing.
func TestReportIfLinkedLinkedTask(t *testing.T) {
	r := newReportEnv(t, reportCaps, statuses3...)
	r.mustRun("task", "move", r.task, "doing")
	var out reportJSON
	if code := r.json(&out, "tracker", "report", r.task, "--if-linked"); code != 0 || out.Skipped || out.Status == nil {
		t.Fatalf("exit %d: %+v %s", code, out, r.err.String())
	}
	if len(r.reports()) == 0 {
		t.Fatal("no report event written")
	}
}

// d4Tracker is reportRec with a live status a test can override or break, and
// a count of the reads.
type d4Tracker struct {
	*reportRec
	reads    int
	live     *string // when set, the status Issue reports
	issueErr error
	onRead   func() // when set, runs during each Issue call
}

func (d *d4Tracker) Issue(ctx context.Context, key string) (tracker.Issue, error) {
	d.reads++
	if d.onRead != nil {
		d.onRead()
	}
	if d.issueErr != nil {
		return tracker.Issue{}, d.issueErr
	}
	is, err := d.reportRec.Issue(ctx, key)
	if d.live != nil {
		is.Status = *d.live
	}
	return is, err
}

type d4Env struct {
	*reportEnv
	d4 *d4Tracker
}

// newD4Env maps a and b to one status, gives c none, and has a sha-bound
// state that shares its status with onNewCommit.
func newD4Env(t *testing.T, caps tracker.Caps) *d4Env {
	t.Helper()
	wf := filepath.Join(t.TempDir(), "d4.json")
	body := `{
  "name": "d4", "version": 1, "initial": "todo", "branch": "task/{short}-{slug}",
  "states": {
    "todo": { "action": "start" }, "a": { "action": "x" }, "b": { "action": "x" }, "c": { "action": "x" },
    "d": { "action": "x" }, "bound": { "action": "x", "shaBound": true }, "back": { "action": "x" }
  },
  "onNewCommit": "back",
  "transitions": [
    { "from": "*", "to": "a" }, { "from": "*", "to": "b" }, { "from": "*", "to": "c" }, { "from": "*", "to": "d" },
    { "from": "a", "to": "bound", "takes": "sha" }, { "from": "bound", "to": "back" }
  ],
  "tracker": { "report": { "status": { "a": "In Progress", "b": "In Progress", "d": "Done", "bound": "In Review", "back": "In Review" } } }
}`
	if err := os.WriteFile(wf, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &reportEnv{trkEnv: newTrkEnv(t, ghCfg())}
	e.envVars["RIG_WORKFLOW"] = wf
	e.fk = trackertest.New(caps, []tracker.Issue{issue("12", "Twelve")}, []string{"In Progress", "In Review", "Done", "Blocked"})
	e.rec = &reportRec{Tracker: e.fk}
	d := &d4Tracker{reportRec: e.rec}
	e.tr = d
	var v struct{ Short string }
	if code := e.json(&v, "task", "new", "--from", "12"); code != 0 {
		t.Fatalf("task new --from: %d %s", code, e.err.String())
	}
	e.task = v.Short
	d.reads = 0 // task new reads the issue
	return &d4Env{reportEnv: e, d4: d}
}

func (e *d4Env) move(states ...string) {
	e.t.Helper()
	for _, s := range states {
		e.mustRun("task", "move", e.task, s)
	}
}

// reported puts the task in a, reports its status and clears the call logs.
func (e *d4Env) reported() {
	e.t.Helper()
	e.move("a")
	e.mustRun("tracker", "report", e.task, "--status")
	e.rec.log, e.d4.reads = nil, 0
}

// person changes the issue's status on the tracker.
func (e *d4Env) person(status string) {
	e.t.Helper()
	if _, err := e.fk.SetStatus(context.Background(), "12", status); err != nil {
		e.t.Fatal(err)
	}
}

type d4JSON struct {
	reportJSON
	TrackerStatus string
}

func (e *d4Env) report(args ...string) d4JSON {
	e.t.Helper()
	var out d4JSON
	if code := e.json(&out, append([]string{"tracker", "report", e.task}, args...)...); code != 0 {
		e.t.Fatalf("report %v: exit %d: %s", args, code, e.err.String())
	}
	return out
}

func (e *d4Env) wantLeftAlone(out d4JSON, events int) {
	e.t.Helper()
	if !out.Skipped || out.TrackerStatus != "Blocked" || out.Status != nil || len(e.rec.log) != 0 || len(e.reports()) != events {
		e.t.Fatalf("not left alone: %+v calls %v events %d", out, e.rec.log, len(e.reports()))
	}
}

func (e *d4Env) wantSent(out d4JSON, events int) {
	e.t.Helper()
	if out.Skipped || out.TrackerStatus != "" || out.Status == nil || !slices.Equal(e.rec.log, []string{"status In Progress"}) || len(e.reports()) != events {
		e.t.Fatalf("not sent: %+v calls %v events %d", out, e.rec.log, len(e.reports()))
	}
}

// AC1: with no move, the person's status stays and the report says so.
func TestReportAuditD4PersonChangeStays(t *testing.T) {
	e := newD4Env(t, reportCaps)
	e.reported()
	e.person("Blocked")
	e.wantLeftAlone(e.report("--status"), 1)
	e.mustRun("tracker", "report", e.task, "--status")
	want := e.task + `  12  skipped: the tracker shows "Blocked", not "In Progress"; left as it is, because the task has not moved since the last report` + "\n"
	if got := e.out.String(); got != want {
		t.Fatalf("text %q, want %q", got, want)
	}
	// With a comment in the same run the sentence follows the comment's line.
	e.mustRun("tracker", "report", e.task)
	lines := strings.Split(strings.TrimRight(e.out.String(), "\n"), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "comment state #1") || !strings.HasPrefix(lines[1], "  ") ||
		!strings.Contains(lines[1], `the tracker shows "Blocked"`) {
		t.Fatalf("text with a comment: %q", e.out.String())
	}
}

// AC2: A -> C -> A counts as a move, so rig's status is sent again.
func TestReportAuditD4ReturnSendsAgain(t *testing.T) {
	e := newD4Env(t, reportCaps)
	e.reported()
	e.person("Blocked")
	e.move("c", "a")
	e.wantSent(e.report("--status"), 2)
}

// AC3: two states with one status.
func TestReportAuditD4SharedStatus(t *testing.T) {
	for name, path := range map[string][]string{"direct": {"b"}, "through c": {"c", "b"}} {
		t.Run(name, func(t *testing.T) {
			e := newD4Env(t, reportCaps)
			e.reported()
			e.person("Blocked")
			e.move(path...)
			e.wantSent(e.report("--status"), 2)

			e.move("a")
			e.rec.log = nil
			out := e.report("--status")
			if !out.Skipped || out.TrackerStatus != "" || out.Status != nil || len(e.rec.log) != 0 || len(e.reports()) != 3 {
				t.Fatalf("same status: %+v calls %v", out, e.rec.log)
			}
			// No move since the check, so no second event.
			e.mustRun("tracker", "report", e.task, "--status")
			if !strings.Contains(e.out.String(), "already reported") || len(e.reports()) != 3 {
				t.Fatalf("text %q, events %d", e.out.String(), len(e.reports()))
			}
		})
	}
}

// AC4: a comment-only report after the move does not hide the move.
func TestReportAuditD4CommentOnlyBetween(t *testing.T) {
	e := newD4Env(t, reportCaps)
	e.reported()
	e.person("Blocked")
	e.move("b")
	e.mustRun("tracker", "report", e.task, "--comment", "state")
	e.rec.log = nil
	e.wantSent(e.report("--status"), 3)
}

// AC5: a live status equal to the wanted name but for case, or to the
// recorded `to`, is not another one.
func TestReportAuditD4SameStatusNotDifferent(t *testing.T) {
	for _, live := range []string{" in progress ", "OPENED"} {
		e := newD4Env(t, reportCaps)
		e.rec.reachedAs = "opened"
		e.reported()
		e.d4.live = &live
		out := e.report("--status")
		if !out.Skipped || out.TrackerStatus != "" || len(out.Warnings) != 0 || len(e.rec.log) != 0 {
			t.Fatalf("%q: %+v calls %v", live, out, e.rec.log)
		}
	}
}

// AC6: a status that cannot be read warns with no move, and is sent after one.
func TestReportAuditD4UnreadableStatus(t *testing.T) {
	empty := ""
	for name, breakIt := range map[string]func(*d4Tracker){
		"error": func(d *d4Tracker) { d.issueErr = errors.New("offline") },
		"empty": func(d *d4Tracker) { d.live = &empty },
	} {
		t.Run(name, func(t *testing.T) {
			e := newD4Env(t, reportCaps)
			e.reported()
			breakIt(e.d4)
			out := e.report("--status")
			if !out.Skipped || out.TrackerStatus != "" || len(out.Warnings) != 1 || len(e.rec.log) != 0 || len(e.reports()) != 1 {
				t.Fatalf("no move: %+v calls %v", out, e.rec.log)
			}
			e.move("b")
			e.wantSent(e.report("--status"), 2)
		})
	}
}

// AC7: a commit leaves no event, so one status for both states is not a move.
func TestReportAuditD4ShaBoundSharedStatus(t *testing.T) {
	e := newD4Env(t, reportCaps)
	var v struct{ Branch string }
	if code := e.json(&v, "task", "show", e.task); code != 0 || v.Branch == "" {
		t.Fatalf("task show: %d %+v %s", code, v, e.err.String())
	}
	gitc(t, e.repo, "branch", v.Branch)
	e.move("a")
	e.mustRun("task", "move", e.task, "bound", "--sha", gitc(t, e.repo, "rev-parse", v.Branch))
	e.mustRun("tracker", "report", e.task, "--status")
	gitc(t, e.repo, "checkout", "-q", v.Branch)
	gitc(t, e.repo, "commit", "-q", "--allow-empty", "-m", "more")
	gitc(t, e.repo, "checkout", "-q", "main")
	e.person("Blocked")
	e.rec.log = nil
	e.wantLeftAlone(e.report("--status"), 1)
}

// AC8: --dry-run decides as a real run does and writes nothing; a --once
// repeat ends before the tracker is read.
func TestReportAuditD4DryRunAndOnce(t *testing.T) {
	e := newD4Env(t, reportCaps)
	e.move("a")
	e.mustRun("tracker", "report", e.task, "--status", "--once", "k1")
	e.person("Blocked")
	e.rec.log = nil
	e.wantLeftAlone(e.report("--status", "--dry-run"), 1)

	e.d4.reads = 0
	e.mustRun("tracker", "report", e.task, "--status", "--once", "k1")
	if e.d4.reads != 0 || !strings.Contains(e.out.String(), "repeat") {
		t.Fatalf("once: %d reads, %q", e.d4.reads, e.out.String())
	}

	e.move("c", "a")
	out := e.report("--status", "--dry-run")
	if out.Skipped || out.Status == nil || out.Status.To != "In Progress" || len(e.rec.log) != 0 || len(e.reports()) != 1 {
		t.Fatalf("dry after a move: %+v calls %v", out, e.rec.log)
	}
}

// AC9: only a repeated status costs a read.
func TestReportAuditD4NoNeedlessRead(t *testing.T) {
	e := newD4Env(t, reportCaps)
	e.move("a")
	e.report("--status") // first report
	e.move("d")
	e.report("--status") // changed status
	e.report("--comment", "state")
	if e.d4.reads != 0 {
		t.Fatalf("%d reads", e.d4.reads)
	}
	e.report("--status")
	if e.d4.reads != 1 {
		t.Fatalf("a repeat: %d reads", e.d4.reads)
	}

	n := newD4Env(t, tracker.Caps{Comment: true})
	n.move("a")
	n.report("--status")
	n.report("--status")
	if n.d4.reads != 0 {
		t.Fatalf("cannot set a status: %d reads", n.d4.reads)
	}
}

// AC11: a skip after a move records the check, so a later change by a person
// is the newest one.
func TestReportAuditD4PersonAfterCheck(t *testing.T) {
	e := newD4Env(t, reportCaps)
	e.reported()
	e.move("b")
	if out := e.report("--status"); !out.Skipped || len(e.rec.log) != 0 {
		t.Fatalf("same status: %+v calls %v", out, e.rec.log)
	}
	e.person("Blocked")
	e.wantLeftAlone(e.report("--status"), 2)
	if is, err := e.fk.Issue(context.Background(), "12"); err != nil || is.Status != "Blocked" {
		t.Fatalf("tracker shows %q, %v", is.Status, err)
	}
	e.move("a")
	e.wantSent(e.report("--status"), 3)
}

// AC12: the check event holds the live status as the tracker spells it, shares
// one event with a comment, and is never shown as a sent status.
func TestReportAuditD4CheckEvent(t *testing.T) {
	e := newD4Env(t, reportCaps)
	e.reported()
	e.move("b")
	live := "IN PROGRESS"
	e.d4.live = &live

	e.mustRun("tracker", "report", e.task, "--dry-run")
	if len(e.reports()) != 1 {
		t.Fatalf("dry run wrote: %d events", len(e.reports()))
	}

	out := e.report("--once", "k1")
	if out.Skipped || out.Status != nil || out.Comment == nil || !slices.Equal(e.rec.log, []string{"comment"}) {
		t.Fatalf("%+v calls %v", out, e.rec.log)
	}
	evs := e.reports()
	if len(evs) != 2 {
		t.Fatalf("%d events, want 2", len(evs))
	}
	var d store.TrackerReportData
	if err := json.Unmarshal(evs[1].Data, &d); err != nil {
		t.Fatal(err)
	}
	if d.Comment == nil || d.Status == nil || *d.Status != (store.ReportStatus{From: live, To: live, Asked: "In Progress"}) {
		t.Fatalf("event %s", evs[1].Data)
	}

	e.d4.reads = 0
	e.mustRun("tracker", "report", e.task, "--once", "k1")
	if e.d4.reads != 0 || !strings.Contains(e.out.String(), "repeat") {
		t.Fatalf("once: %d reads, %q", e.d4.reads, e.out.String())
	}

	// A check beside nothing else: the text claims no send.
	e.move("a")
	e.mustRun("tracker", "report", e.task, "--status")
	if got, want := e.out.String(), e.task+"  12  skipped: already reported; nothing sent\n"; got != want || len(e.reports()) != 3 {
		t.Fatalf("text %q, events %d", got, len(e.reports()))
	}
}

// A check that cannot be recorded is exit 2 and does not claim a send.
func TestReportAuditD4CheckNotRecorded(t *testing.T) {
	e := newD4Env(t, reportCaps)
	e.reported()
	e.move("b")
	e.d4.onRead = func() { e.mustRun("task", "unlink", e.task) }
	code := e.run("tracker", "report", e.task, "--status")
	if msg := e.err.String(); code != 2 || !strings.Contains(msg, "could not record") || strings.Contains(msg, "sent") {
		t.Fatalf("exit %d: %q", code, msg)
	}
}
