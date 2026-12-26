package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/features"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
	"github.com/AindriuB/rig/internal/workflow"
)

// runIn runs a command on a, returning its exit code, stdout and stderr.
func runIn(a *app, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	a.stdout, a.stderr = &out, &errOut
	code := a.run(ctx, args)
	return code, out.String(), errOut.String()
}

func eventCount(t *testing.T, st store.Store, ref, kind string) int {
	t.Helper()
	evs, err := st.Events(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func mustFindings(t *testing.T, st store.Store, id string) []store.Finding {
	t.Helper()
	fs, err := st.Findings(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func reviewLoopPath(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "internal", "workflow", "testdata", "review-loop.json"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type addJSON struct {
	Finding   store.Finding `json:"finding"`
	Duplicate bool          `json:"duplicate"`
}

func TestFindingAddAndDuplicate(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)

	code, out, errOut := runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "Nil  deref", "--path", "a.go:10", "--json")
	if code != 0 {
		t.Fatalf("add: %d %s", code, errOut)
	}
	var top map[string]json.RawMessage
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &top); err != nil || len(top) != 2 || json.Unmarshal(top["finding"], &raw) != nil {
		t.Fatalf("add json: %v %s", err, out)
	}
	if string(top["duplicate"]) != "false" {
		t.Fatalf("duplicate = %s", top["duplicate"])
	}
	var got addJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Duplicate {
		t.Fatalf("add json: %v %s", err, out)
	}
	for _, k := range []string{"id", "short", "task", "severity", "status", "key", "summary", "path", "counters", "created", "updated"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("finding JSON lacks %q: %s", k, out)
		}
	}
	if got.Finding.Status != "open" || got.Finding.Key != "P1|a.go|nil deref" {
		t.Errorf("finding: %+v", got.Finding)
	}

	// Same key (line, case and spacing differ): no new event.
	code, out, _ = runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "nil deref", "--path", "a.go:99", "--json")
	if code != 0 {
		t.Fatalf("duplicate exits %d", code)
	}
	var dup addJSON
	if err := json.Unmarshal([]byte(out), &dup); err != nil || !dup.Duplicate || dup.Finding.ID != got.Finding.ID {
		t.Fatalf("duplicate json: %v %s", err, out)
	}
	if n := eventCount(t, st, task.ID, store.KindFinding); n != 1 {
		t.Fatalf("%d finding events, want 1", n)
	}

	// Once fixed, the same finding is new again.
	if code, _, e := runIn(a, "finding", "set", task.Short, got.Finding.Short, "--status", "fixed"); code != 0 {
		t.Fatalf("set: %d %s", code, e)
	}
	_, out, _ = runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "nil deref", "--path", "a.go", "--json")
	if strings.Contains(out, `"duplicate": true`) {
		t.Fatalf("a fixed finding still dedupes: %s", out)
	}
}

func TestFindingAddSnapshotsCounters(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)
	if _, err := st.Update(ctx, task.ID, func(store.Task, []store.Finding) ([]store.Event, error) {
		ev, err := store.NewEvent(store.KindCount, store.CountData{Counter: "rounds", By: 2})
		return []store.Event{ev}, err
	}); err != nil {
		t.Fatal(err)
	}
	if code, _, e := runIn(a, "finding", "add", task.Short, "--severity", "P2", "--summary", "x"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	fs := mustFindings(t, st, task.ID)
	if len(fs) != 1 || fs[0].Counters["rounds"] != 2 {
		t.Fatalf("counters %v", fs)
	}
}

func TestFindingUsageAndWorkflowErrors(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)
	for name, args := range map[string][]string{
		"unknown severity": {"finding", "add", task.Short, "--severity", "P9", "--summary", "x"},
		"unknown field":    {"finding", "add", task.Short, "--severity", "P1", "--summary", "x", "--field", "route=a"},
		"unknown flag":     {"finding", "add", task.Short, "--severity", "P1", "--summary", "x", "--bogus"},
		"no summary":       {"finding", "add", task.Short, "--severity", "P1"},
		"no task":          {"finding", "add", "--severity", "P1", "--summary", "x"},
		"missing task":     {"finding", "add", "nope", "--severity", "P1", "--summary", "x"},
		"unknown sub":      {"finding", "frob"},
		"no sub":           {"finding"},
		"list bad status":  {"finding", "list", task.Short, "--status", "weird"},
		"list unknown flg": {"finding", "list", task.Short, "--bogus"},
		"set bad status":   {"finding", "set", task.Short, "f-x", "--status", "weird"},
		"set no finding":   {"finding", "set", task.Short, "f-nope", "--status", "fixed"},
	} {
		if code, _, _ := runIn(a, args...); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
	if n := eventCount(t, st, task.ID, store.KindFinding); n != 0 {
		t.Fatalf("%d finding events written by failures", n)
	}
}

func TestFindingFields(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	loop := reviewLoopPath(t)
	a.getenv = func(k string) string {
		if k == "RIG_WORKFLOW" {
			return loop
		}
		return ""
	}
	wf, _, err := a.loadWorkflow(ctx, a.cwd)
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(ctx, store.NewTask{Slug: "s", Title: "S", Initial: wf.Initial, Workflow: store.WorkflowRef{Name: wf.Name, Version: wf.Version}})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, e := runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "x", "--field", "route=implementer"); code != 0 {
		t.Fatalf("field add: %d %s", code, e)
	}
	if code, _, _ := runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "y", "--field", "route=nobody"); code != 2 {
		t.Fatalf("bad enum value: exit %d", code)
	}
	fs := mustFindings(t, st, task.ID)
	if len(fs) != 1 || fs[0].Fields["route"] != "implementer" {
		t.Fatalf("fields: %v", fs)
	}
}

func TestFindingListOrderAndBlocking(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)
	// The test workflow's only noOpenFindings gate names P1, so P2 is not
	// blocking. Added oldest first: P2 a, P1 b, P2 c, P1 d.
	for _, f := range [][2]string{{"P2", "a"}, {"P1", "b"}, {"P2", "c"}, {"P1", "d"}} {
		if code, _, e := runIn(a, "finding", "add", task.Short, "--severity", f[0], "--summary", f[1]); code != 0 {
			t.Fatalf("add: %d %s", code, e)
		}
	}
	list := func(args ...string) string {
		t.Helper()
		code, out, e := runIn(a, append([]string{"finding", "list", task.Short, "--json"}, args...)...)
		if code != 0 {
			t.Fatalf("list: %d %s", code, e)
		}
		var fs []store.Finding
		if err := json.Unmarshal([]byte(out), &fs); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		var got string
		for _, f := range fs {
			got += f.Summary
		}
		return got
	}
	if got := list(); got != "bdac" {
		t.Fatalf("order %q, want bdac", got)
	}
	if got := list("--blocking"); got != "bd" {
		t.Fatalf("blocking %q, want bd", got)
	}

	// --blocking is what a noOpenFindings gate counts: the move to reviewed
	// is refused while it lists anything, and allowed once it is empty.
	w, err := a.openWork(ctx, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.move(ctx, task.Short, "reviewed", workflow.Args{}); a.storeFail("task", err) != 1 {
		t.Fatalf("move with blocking findings: %v, want a refusal", err)
	}
	for _, f := range mustFindings(t, st, task.ID) {
		if f.Severity == "P1" {
			if code, _, e := runIn(a, "finding", "set", task.Short, f.Short, "--status", "wontfix"); code != 0 {
				t.Fatalf("set: %d %s", code, e)
			}
		}
	}
	if got := list("--blocking"); got != "" {
		t.Fatalf("blocking after resolving: %q", got)
	}
	if got := list("--status", "wontfix", "--status=open"); got != "bdac" {
		t.Fatalf("repeated --status %q", got)
	}
	if got := list("--status", "wontfix"); got != "bd" {
		t.Fatalf("--status wontfix %q", got)
	}
	if _, err := w.move(ctx, task.Short, "reviewed", workflow.Args{}); err != nil {
		t.Fatalf("move with none blocking: %v", err)
	}
}

func TestFindingSetJSON(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)
	runIn(a, "finding", "add", task.Short, "--severity", "P2", "--summary", "x")
	f := mustFindings(t, st, task.ID)[0]
	for _, ref := range []string{f.Short, f.ID} {
		code, out, e := runIn(a, "finding", "set", task.Short, ref, "--status", "deferred", "--json")
		var got store.Finding
		if code != 0 || json.Unmarshal([]byte(out), &got) != nil || got.Status != "deferred" || got.ID != f.ID {
			t.Fatalf("set by %s: %d %s %s", ref, code, out, e)
		}
	}
	if n := eventCount(t, st, task.ID, store.KindFindingStatus); n != 1 {
		t.Fatalf("%d status events, want 1 (second set was a no-op)", n)
	}
}

func TestFindingAddValuesAreNotFlags(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)
	code, _, e := runIn(a, "finding", "add", task.Short, "--severity", "P2", "--summary", "--field=route=implementer")
	if code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	fs := mustFindings(t, st, task.ID)
	if len(fs) != 1 || fs[0].Summary != "--field=route=implementer" || len(fs[0].Fields) != 0 {
		t.Fatalf("saved %+v", fs)
	}
	code, out, e := runIn(a, "finding", "add", task.Short, "--severity", "P2", "--summary", "--json")
	if code != 0 || strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Fatalf("add: %d %q %s", code, out, e)
	}
	if fs = mustFindings(t, st, task.ID); len(fs) != 2 || fs[1].Summary != "--json" {
		t.Fatalf("saved %+v", fs)
	}
}

// readbackStore runs hook once, just before the first Findings read after an
// Update, as a concurrent writer would.
type readbackStore struct {
	store.Store
	armed bool
	hook  func()
}

func (r *readbackStore) Update(ctx context.Context, ref string, next func(store.Task, []store.Finding) ([]store.Event, error)) (store.Task, error) {
	t, _, err := r.UpdateEvents(ctx, ref, next)
	return t, err
}

func (r *readbackStore) UpdateEvents(ctx context.Context, ref string, next func(store.Task, []store.Finding) ([]store.Event, error)) (store.Task, []store.Event, error) {
	t, evs, err := r.Store.UpdateEvents(ctx, ref, next)
	r.armed = true
	return t, evs, err
}

func (r *readbackStore) Findings(ctx context.Context, ref string) ([]store.Finding, error) {
	if r.armed && r.hook != nil {
		r.armed = false
		r.hook()
	}
	return r.Store.Findings(ctx, ref)
}

func TestFindingAddAndSetSurviveConcurrentChange(t *testing.T) {
	mem := memstore.New(store.Options{Now: tick()})
	r := &readbackStore{Store: mem}
	a, _ := workApp(t, r)
	task := newTask(t, mem)
	fixAll := func() {
		for _, f := range mustFindings(t, mem, task.ID) {
			_, _ = mem.Update(ctx, task.ID, func(store.Task, []store.Finding) ([]store.Event, error) {
				ev, _ := store.NewEvent(store.KindFindingStatus, store.FindingStatusData{Finding: f.ID, Status: store.StatusFixed})
				return []store.Event{ev}, nil
			})
		}
	}
	r.hook = fixAll
	code, out, e := runIn(a, "finding", "add", task.Short, "--severity", "P2", "--summary", "mine", "--json")
	var got addJSON
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || got.Finding.Summary != "mine" || got.Duplicate {
		t.Fatalf("add: %d %s %s", code, out, e)
	}
	r.hook = nil
	runIn(a, "finding", "add", task.Short, "--severity", "P2", "--summary", "other")
	other := mustFindings(t, mem, task.ID)[1]
	r.hook = func() {
		_, _ = mem.Update(ctx, task.ID, func(store.Task, []store.Finding) ([]store.Event, error) {
			ev, _ := store.NewEvent(store.KindFindingStatus, store.FindingStatusData{Finding: other.ID, Status: store.StatusDeferred})
			return []store.Event{ev}, nil
		})
	}
	code, out, e = runIn(a, "finding", "set", task.Short, other.Short, "--status", "wontfix", "--json")
	var set store.Finding
	if code != 0 || json.Unmarshal([]byte(out), &set) != nil || set.ID != other.ID {
		t.Fatalf("set: %d %s %s", code, out, e)
	}
}

// TestFindingNoteEndToEnd runs both commands on a gitref store in a throwaway
// repository, under the review-loop workflow.
func TestFindingNoteEndToEnd(t *testing.T) {
	repo, _ := newRepo(t)
	loop := reviewLoopPath(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(t.TempDir(), "none"))
	a := &app{cwd: repo, getenv: func(k string) string {
		switch k {
		case "RIG_WORKFLOW":
			return loop
		case "RIG_ACTOR":
			return "tester"
		}
		return ""
	}}
	w, err := a.openWork(ctx, "", true)
	if err != nil {
		t.Fatal(err)
	}
	task, err := w.st.CreateTask(ctx, store.NewTask{Slug: "s", Title: "S", Initial: w.wf.Initial, Workflow: store.WorkflowRef{Name: w.wf.Name, Version: w.wf.Version}})
	if err != nil {
		t.Fatal(err)
	}

	code, out, e := runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "boom", "--field", "route=orchestrator", "--json")
	if code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	if code, out2, _ := runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "boom", "--json"); code != 0 || !strings.Contains(out2, `"duplicate": true`) {
		t.Fatalf("duplicate: %d %s", code, out2)
	}
	if n := eventCount(t, w.st, task.ID, store.KindFinding); n != 1 {
		t.Fatalf("%d finding events, want 1", n)
	}
	var added addJSON
	if err := json.Unmarshal([]byte(out), &added); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runIn(a, "finding", "list", task.Short, "--blocking", "--json")
	if code != 0 || !strings.Contains(out, added.Finding.ID) {
		t.Fatalf("blocking list: %d %s", code, out)
	}
	if code, _, _ := runIn(a, "finding", "set", task.Short, added.Finding.Short, "--status", "fixed"); code != 0 {
		t.Fatal("set failed")
	}
	if _, out, _ = runIn(a, "finding", "list", task.Short, "--json"); strings.TrimSpace(out) != "[]" {
		t.Fatalf("open list after fix: %s", out)
	}
	if code, _, _ := runIn(a, "note", "add", task.Short, "--kind", "decision", "--text", "ship it"); code != 0 {
		t.Fatal("note add failed")
	}
	if code, _, _ := runIn(a, "note", "add", "--kind", "history", "--text", "repo-wide"); code != 0 {
		t.Fatal("repo note add failed")
	}
	_, out, _ = runIn(a, "note", "list", task.Short, "--json")
	if !strings.Contains(out, "ship it") || strings.Contains(out, "repo-wide") {
		t.Fatalf("task notes: %s", out)
	}
	_, out, _ = runIn(a, "note", "list", "--json")
	if !strings.Contains(out, "repo-wide") {
		t.Fatalf("repository notes: %s", out)
	}
}

func TestFindingTitle(t *testing.T) {
	long := "The dispatcher forgets to release the lock when a hook fails halfway through"
	cases := map[string]string{
		"short":          "nil deref",
		"first sentence": "Lock leaks. It also hangs the next caller for a very long time indeed",
		"long cut":       long,
		"cut in a word":  "The dispatcher forgets to release the lock when a hook failed halfway through",
	}
	want := map[string]string{
		"short":          "nil deref",
		"first sentence": "Lock leaks",
		"long cut":       "The dispatcher forgets to release the lock when a hook fails…",
		"cut in a word":  "The dispatcher forgets to release the lock when a hook…",
	}
	for name, in := range cases {
		got := findingTitle(in)
		if got != want[name] {
			t.Errorf("%s: %q, want %q", name, got, want[name])
		}
		if strings.Contains(name, "cut") && len([]rune(got)) > maxTitleRunes+1 {
			t.Errorf("%s: title too long: %q", name, got)
		}
	}
	if findingFull("nil deref") != "" {
		t.Error("whole summary should have no second line")
	}
	if findingFull("Lock leaks. More") != "    Lock leaks. More\n" {
		t.Errorf("full line: %q", findingFull("Lock leaks. More"))
	}
}

func TestFindingTextNamesTitleFirst(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)
	code, out, e := runIn(a, "finding", "add", task.Short, "--severity", "P2", "--summary", "Lock leaks. It hangs the next caller")
	if code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	f := mustFindings(t, st, task.ID)[0]
	if !strings.HasPrefix(out, "Lock leaks ("+f.Short+") P2 on ") || !strings.Contains(out, "\n    Lock leaks. It hangs the next caller\n") {
		t.Errorf("add text: %q", out)
	}
	_, out, _ = runIn(a, "finding", "list", task.Short)
	if !strings.HasPrefix(out, "Lock leaks ("+f.Short+")  P2  open") || !strings.Contains(out, "\n    Lock leaks. It hangs") {
		t.Errorf("list text: %q", out)
	}
	_, out, _ = runIn(a, "finding", "set", task.Short, f.Short, "--status", "fixed")
	if out != "Lock leaks ("+f.Short+") is fixed\n" {
		t.Errorf("set text: %q", out)
	}
}

// staleApp is an app on a task whose branch exists, with its first commit.
func staleApp(t *testing.T) (a *app, st store.Store, task store.Task, branch, first string) {
	t.Helper()
	st = memstore.New(store.Options{Now: tick()})
	a, _ = workApp(t, st)
	task = newTask(t, st)
	branch = "task/" + task.Short + "-s"
	gitc(t, a.cwd, "branch", branch)
	return a, st, task, branch, gitc(t, a.cwd, "rev-parse", branch)
}

func advance(t *testing.T, a *app, branch string) string {
	t.Helper()
	gitc(t, a.cwd, "checkout", "-q", branch)
	gitc(t, a.cwd, "commit", "-q", "--allow-empty", "-m", "more")
	sha := gitc(t, a.cwd, "rev-parse", "HEAD")
	gitc(t, a.cwd, "checkout", "-q", "main")
	return sha
}

func TestFindingAddSha(t *testing.T) {
	a, st, task, _, head := staleApp(t)
	add := func(sha string) (int, string, string) {
		return runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "s "+sha, "--sha", sha, "--json")
	}
	code, out, e := add(head)
	var got addJSON
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || got.Finding.Sha != head {
		t.Fatalf("add: %d %s %s", code, out, e)
	}
	for name, tc := range map[string]struct {
		sha  string
		code int
		want string
	}{
		"short":   {"abc123", 2, "usage"},
		"non-hex": {strings.Repeat("g", 40), 2, "usage"},
		"upper":   {strings.ToUpper(head), 2, "usage"},
		"unknown": {strings.Repeat("a", 40), 1, "sha-unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			code, out, _ := add(tc.sha)
			if code != tc.code || !strings.Contains(out, `"code":"`+tc.want+`"`) {
				t.Errorf("exit %d, %s", code, out)
			}
		})
	}
	if n := len(mustFindings(t, st, task.ID)); n != 1 {
		t.Errorf("%d findings after refusals, want 1", n)
	}
}

func TestFindingListStale(t *testing.T) {
	a, st, task, branch, first := staleApp(t)
	runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "old", "--sha", first)
	runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "plain")
	second := advance(t, a, branch)
	runIn(a, "finding", "add", task.Short, "--severity", "P2", "--summary", "new", "--sha", second)
	// A sha written through the store that is not in the object store (test 5).
	ev, err := store.NewEvent(store.KindFinding, store.FindingData{Severity: "P2", Key: "k", Summary: "gone", Sha: strings.Repeat("b", 40)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Update(ctx, task.ID, func(store.Task, []store.Finding) ([]store.Event, error) { return []store.Event{ev}, nil }); err != nil {
		t.Fatal(err)
	}

	code, out, e := runIn(a, "finding", "list", task.Short, "--json")
	var rows []struct {
		Summary     string `json:"summary"`
		Stale       *bool  `json:"stale"`
		StaleReason string `json:"staleReason"`
	}
	if code != 0 || e != "" || json.Unmarshal([]byte(out), &rows) != nil {
		t.Fatalf("list: %d %q %s", code, e, out)
	}
	got := map[string]string{}
	for _, r := range rows {
		switch {
		case r.Stale == nil:
			got[r.Summary] = "none"
		case *r.Stale:
			got[r.Summary] = r.StaleReason
		default:
			got[r.Summary] = "current"
		}
	}
	want := map[string]string{"old": "older", "plain": "none", "new": "current", "gone": "missing"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q (all %v)", k, got[k], v, got)
		}
	}
	_, text, _ := runIn(a, "finding", "list", task.Short)
	if !strings.Contains(text, "  stale: older\n") || strings.Count(text, "stale:") != 2 {
		t.Errorf("text list:\n%s", text)
	}
	// Stale open findings still block.
	_, blk, _ := runIn(a, "finding", "list", task.Short, "--blocking", "--json")
	var b []store.Finding
	if json.Unmarshal([]byte(blk), &b) != nil || len(b) < 2 {
		t.Errorf("blocking list: %s", blk)
	}
}

func TestFindingAddAuditF1ListFields(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	path := f1Workflow(t)
	a.getenv = func(k string) string {
		if k == "RIG_WORKFLOW" {
			return path
		}
		return ""
	}
	task, err := st.CreateTask(ctx, store.NewTask{Slug: "s", Title: "S", Initial: "open", Workflow: store.WorkflowRef{Name: "f1", Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, e := runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "x",
		"--field", "repro=Returns 200, not 500", "--field", "route=first", "--field", "repro=then, this", "--field", "route=last"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	wantFields(t, mustFindings(t, st, task.ID)[0].Fields, `{"repro":["Returns 200, not 500","then, this"],"route":"last"}`)
}

func TestFindingAddAuditF1RepeatedEmptyListField(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	path := f1Workflow(t)
	a.getenv = func(k string) string {
		if k == "RIG_WORKFLOW" {
			return path
		}
		return ""
	}
	task, err := st.CreateTask(ctx, store.NewTask{Slug: "s", Title: "S", Initial: "open", Workflow: store.WorkflowRef{Name: "f1", Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, e := runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "x",
		"--field", "repro=", "--field", "repro="); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	wantFields(t, mustFindings(t, st, task.ID)[0].Fields, `{"repro":[]}`)
}

// closing is an app on a task with one open finding, and the branch head.
func closing(t *testing.T) (a *app, st store.Store, task store.Task, id, head string) {
	t.Helper()
	a, st, task, _, head = staleApp(t)
	if code, _, e := runIn(a, "finding", "add", task.Short, "--severity", "P1", "--summary", "boom"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	return a, st, task, mustFindings(t, st, task.ID)[0].ID, head
}

// statusData is the payloads of the task's finding-status events, with their ids.
func statusData(t *testing.T, st store.Store, ref string) (data []store.FindingStatusData, ids []string) {
	t.Helper()
	evs, err := st.Events(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Kind != store.KindFindingStatus {
			continue
		}
		var d store.FindingStatusData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			t.Fatal(err)
		}
		data, ids = append(data, d), append(ids, e.ID)
	}
	return data, ids
}

// Actors and once keys come from the real store, so this and the once test run
// on a repository.
func TestFindingSetResolution(t *testing.T) {
	e := newHookEnv(t, kindHooks("count"))
	task := e.newTask("r")
	head := gitc(t, e.repo, "rev-parse", "HEAD")
	add := func(summary string) string {
		e.mustRig("finding", "add", task, "--severity", "P1", "--summary", summary)
		var fl []store.Finding
		if err := json.Unmarshal([]byte(e.mustRig("finding", "list", task, "--json").out), &fl); err != nil || len(fl) != 1 {
			t.Fatalf("list: %v %v", fl, err)
		}
		return fl[0].ID
	}
	id := add("boom")
	out := e.mustRig("finding", "set", task, id, "--status", "fixed", "--sha", head, "--reason", "added the owner check", "--actor", "ann", "--json").out
	var got store.Finding
	if json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("set: %s", out)
	}
	if r := got.Resolution; r == nil || r.Sha != head || r.Reason != "added the owner check" || r.Actor != "ann" || r.Amended != nil {
		t.Fatalf("resolution %+v", got.Resolution)
	}
	out = e.mustRig("finding", "list", task, "--status", "fixed", "--json").out
	var rows []store.Finding
	if json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 || rows[0].Resolution == nil || rows[0].Resolution.Sha != head {
		t.Fatalf("list json: %s", out)
	}
	out = e.mustRig("finding", "list", task, "--status", "fixed").out
	want := "    claimed at " + head[:12] + "  closed by ann\n    reason: added the owner check\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("list text %q, want suffix %q", out, want)
	}
	e.mustRig("finding", "set", task, id, "--status", "fixed", "--reason", "and a test", "--actor", "bob")
	out = e.mustRig("finding", "list", task, "--status", "fixed").out
	want = "    claimed at " + head[:12] + "  closed by ann  amended by bob\n    reason: and a test\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("amended list text %q, want suffix %q", out, want)
	}
	// A close without a commit says who closed it and why.
	other := add("other")
	e.mustRig("finding", "set", task, other, "--status", "wontfix", "--reason", "by design", "--actor", "ann")
	out = e.mustRig("finding", "list", task, "--status", "wontfix").out
	if !strings.HasSuffix(out, "\n    closed by ann\n    reason: by design\n") || strings.Contains(out, "claimed") {
		t.Errorf("no commit: %q", out)
	}
	if !slices.Contains(features.List(), "finding-resolution") {
		t.Errorf("features %v", features.List())
	}
}

func TestFindingSetResolutionRefusals(t *testing.T) {
	a, st, task, id, head := closing(t)
	for name, tc := range map[string]struct {
		status string
		flags  []string
		code   int
		want   string
	}{
		"short sha":        {"fixed", []string{"--sha", "abc123"}, 2, "usage"},
		"upper sha":        {"fixed", []string{"--sha", strings.ToUpper(head)}, 2, "usage"},
		"empty sha":        {"fixed", []string{"--sha", ""}, 2, "usage"},
		"blank reason":     {"fixed", []string{"--reason", " \t"}, 2, "usage"},
		"empty reason":     {"fixed", []string{"--reason="}, 2, "usage"},
		"sha with open":    {"open", []string{"--sha", head}, 2, "usage"},
		"reason with open": {"open", []string{"--reason", "r"}, 2, "usage"},
		"unknown commit":   {"fixed", []string{"--sha", strings.Repeat("a", 40), "--reason", "r"}, 1, "sha-unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"finding", "set", task.Short, id, "--status", tc.status, "--json"}, tc.flags...)
			code, out, e := runIn(a, args...)
			if code != tc.code || !strings.Contains(out, `"code":"`+tc.want+`"`) {
				t.Errorf("exit %d, %s %s", code, out, e)
			}
		})
	}
	if n := eventCount(t, st, task.ID, store.KindFindingStatus); n != 0 {
		t.Errorf("%d events after refusals, want 0", n)
	}
}

func TestFindingSetResolutionAmend(t *testing.T) {
	a, st, task, id, head := closing(t)
	set := func(args ...string) {
		t.Helper()
		if code, _, e := runIn(a, append([]string{"finding", "set", task.Short, id}, args...)...); code != 0 {
			t.Fatalf("set %v: %d %s", args, code, e)
		}
	}
	count := func() int { return eventCount(t, st, task.ID, store.KindFindingStatus) }

	set("--status", "fixed") // bare
	set("--status", "fixed") // adds nothing
	if n := count(); n != 1 {
		t.Fatalf("%d events, want 1", n)
	}
	set("--status", "fixed", "--sha", head) // adds to a bare close
	set("--status", "fixed", "--sha", head) // equals the stored value
	set("--status", "fixed", "--reason", "why", "--sha", head)
	data, ids := statusData(t, st, task.ID)
	want := []store.FindingStatusData{
		{Finding: id, Status: "fixed"},
		{Finding: id, Status: "fixed", Sha: head, Amends: ids[0]},
		{Finding: id, Status: "fixed", Reason: "why", Amends: ids[0]},
	}
	if !slices.Equal(data, want) {
		t.Fatalf("events %+v, want %+v", data, want)
	}
	if r := mustFindings(t, st, task.ID)[0].Resolution; r == nil || r.Sha != head || r.Reason != "why" {
		t.Fatalf("resolution %+v", r)
	}

	// Another status is a close of its own, not an amendment.
	set("--status", "deferred", "--reason", "later")
	data, _ = statusData(t, st, task.ID)
	if got := data[len(data)-1]; got != (store.FindingStatusData{Finding: id, Status: "deferred", Reason: "later"}) {
		t.Fatalf("new status wrote %+v", got)
	}
	if r := mustFindings(t, st, task.ID)[0].Resolution; r == nil || r.Sha != "" || r.Reason != "later" {
		t.Fatalf("resolution %+v", r)
	}
}

func TestFindingSetResolutionOnce(t *testing.T) {
	e := newHookEnv(t, kindHooks("count"))
	task := e.newTask("o")
	e.mustRig("finding", "add", task, "--severity", "P1", "--summary", "s")
	var fl []store.Finding
	if err := json.Unmarshal([]byte(e.mustRig("finding", "list", task, "--json").out), &fl); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"first", "first", "second"} {
		e.mustRig("finding", "set", task, fl[0].ID, "--status", "fixed", "--reason", reason, "--once", "k")
	}
	n := 0
	for _, ev := range e.events(task) {
		if ev.Kind == store.KindFindingStatus {
			n++
		}
	}
	out := e.mustRig("finding", "list", task, "--status", "fixed").out
	if n != 1 || !strings.Contains(out, "reason: first\n") {
		t.Errorf("%d events, %q", n, out)
	}
}

func TestFindingSetResolutionHook(t *testing.T) {
	e := newHookEnv(t, kindHooks("finding-status"))
	short := e.newTask("h")
	e.mustRig("finding", "add", short, "--severity", "P1", "--summary", "s")
	var added []store.Finding
	if err := json.Unmarshal([]byte(e.mustRig("finding", "list", short, "--json").out), &added); err != nil {
		t.Fatal(err)
	}
	id := added[0].ID
	e.mustRig("finding", "set", short, id, "--status", "fixed")
	e.mustRig("finding", "set", short, id, "--status", "fixed", "--reason", "why")
	e.mustRig("finding", "set", short, id, "--status", "fixed", "--reason", "why")
	got := e.delivered()
	if len(got) != 2 {
		t.Fatalf("delivered %d, want 2: %v", len(got), got)
	}
	data, _ := got[1]["event"].(map[string]any)["data"].(map[string]any)
	if data["reason"] != "why" || data["amends"] != got[0]["event"].(map[string]any)["id"] {
		t.Errorf("hook saw %v", data)
	}
}

// A resolution is a record: the findings gate answers the same with or without.
func TestFindingResolutionChangesNoGate(t *testing.T) {
	for name, flags := range map[string][]string{"bare": nil, "with resolution": {"--reason", "r"}} {
		t.Run(name, func(t *testing.T) {
			a, _, task, id, _ := closing(t)
			if code, _, _ := runIn(a, "task", "move", task.Short, "reviewed"); code != 1 {
				t.Fatalf("move with an open finding: %d", code)
			}
			runIn(a, append([]string{"finding", "set", task.Short, id, "--status", "fixed"}, flags...)...)
			if code, out, e := runIn(a, "task", "move", task.Short, "reviewed"); code != 0 {
				t.Errorf("move: %d %s %s", code, out, e)
			}
		})
	}
}
