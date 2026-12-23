package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/secret"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/tracker/trackertest"
)

func pushWorkflow(t *testing.T, levels string) string {
	t.Helper()
	push := `,
  "tracker": {"push": {"levels": ` + levels + `, "types": ["Bug"]}}`
	if levels == "" {
		push = ""
	}
	wf := `{
  "name": "pw", "version": 1, "initial": "todo",
  "states": {"todo": {"action": "start"}, "done": {"final": true}},
  "transitions": [{"from": "todo", "to": "done"}],
  "fields": {"type": {"type": "string"}}` + push + `
}`
	path := filepath.Join(t.TempDir(), "pw.json")
	if err := os.WriteFile(path, []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func lvl(n int) *int { return &n }

var pushTypes = []tracker.IssueType{
	{Name: "Epic", Level: lvl(3)}, {Name: "Story", Level: lvl(2)}, {Name: "Subtask", Level: lvl(1)}, {Name: "Bug"},
}

var pushCaps = tracker.Caps{Parent: true, Children: true, Types: true, Search: true, Create: true}

type pushEnv struct {
	*trkEnv
	fk *trackertest.Tracker
	// ids maps a slug made by task to its full ULID.
	ids map[string]string
}

func newPushEnv(t *testing.T, caps tracker.Caps) *pushEnv {
	t.Helper()
	e := &pushEnv{trkEnv: newTrkEnv(t, ghCfg())}
	e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, `["Epic","Story","Subtask"]`)
	e.fk = trackertest.New(caps, nil, nil)
	e.fk.Types = pushTypes
	e.tr = e.fk
	return e
}

// task makes a task, under parent when given, and returns its short id.
func (e *pushEnv) task(slug, parent string, fields ...string) string {
	e.t.Helper()
	args := []string{"task", "new", "--slug", slug, "--title", "Title " + slug, "--body", "Body " + slug}
	for _, f := range fields {
		args = append(args, "--field", f)
	}
	var v struct{ Short, ID string }
	if code := e.json(&v, args...); code != 0 {
		e.t.Fatalf("task new %s: %d %s", slug, code, e.err.String())
	}
	if e.ids == nil {
		e.ids = map[string]string{}
	}
	e.ids[slug] = v.ID
	if parent != "" {
		if code := e.run("task", "parent", v.Short, parent); code != 0 {
			e.t.Fatalf("task parent: %d %s", code, e.err.String())
		}
	}
	return v.Short
}

type pushJSON struct {
	DryRun                     bool
	Pushed, Skipped, NotPushed []struct {
		Task, Key, Status, Error, Parent, Type string
		Payload                                map[string]any
	}
}

// tree makes epic > story > subtask and returns their short ids.
func (e *pushEnv) tree() (epic, story, sub string) {
	epic = e.task("epic", "")
	story = e.task("story", epic)
	sub = e.task("sub", story)
	return
}

// marker is the label a pushed task made with this slug carries, computed
// here from the task's ULID without calling pushMarker.
func (e *pushEnv) marker(slug string) string {
	id := e.ids[slug]
	if id == "" {
		e.t.Fatalf("no task made with slug %q", slug)
	}
	sum := sha256.Sum256([]byte(id))
	return "rig/" + pushLabelPart(filepath.Base(e.repo), 24) + "/" + slug + "-" + hex.EncodeToString(sum[:4])
}

func (e *pushEnv) linkOf(short string) *store.External {
	e.t.Helper()
	tk, err := e.st().Task(ctx, short)
	if err != nil {
		e.t.Fatal(err)
	}
	return tk.External
}

func (e *pushEnv) intents(short string) int {
	e.t.Helper()
	tk, _ := e.st().Task(ctx, short)
	evs, _ := e.st().Events(ctx, tk.ID)
	n := 0
	for _, ev := range evs {
		var d store.TrackerPushData
		if ev.Kind == store.KindTrackerPush && json.Unmarshal(ev.Data, &d) == nil && d.Key == "" {
			n++
		}
	}
	return n
}

// keyedRecs returns the task's keyed tracker-push records, oldest first.
func (e *pushEnv) keyedRecs(short string) []store.TrackerPushData {
	e.t.Helper()
	tk, _ := e.st().Task(ctx, short)
	evs, _ := e.st().Events(ctx, tk.ID)
	var out []store.TrackerPushData
	for _, ev := range evs {
		var d store.TrackerPushData
		if ev.Kind == store.KindTrackerPush && json.Unmarshal(ev.Data, &d) == nil && d.Key != "" {
			out = append(out, d)
		}
	}
	return out
}

// externals counts the task's external (link) events.
func (e *pushEnv) externals(short string) int {
	e.t.Helper()
	tk, _ := e.st().Task(ctx, short)
	evs, _ := e.st().Events(ctx, tk.ID)
	n := 0
	for _, ev := range evs {
		if ev.Kind == store.KindExternal {
			n++
		}
	}
	return n
}

// AC1, AC2, AC6: a tree is created parent first, linked with a snapshot that
// shows no drift; a re-run creates nothing, and a new child is created alone.
func TestTrackerPushTreeIsParentFirstAndIdempotent(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic, story, sub := e.tree()
	if code := e.run("tracker", "push", epic, "--tree"); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	c := e.fk.Created
	if len(c) != 3 || c[0].Type != "Epic" || c[1].Type != "Story" || c[2].Type != "Subtask" {
		t.Fatalf("created %+v", c)
	}
	if c[0].ParentKey != "" || c[1].ParentKey != e.linkOf(epic).Key || c[2].ParentKey != e.linkOf(story).Key {
		t.Fatalf("parents %+v", c)
	}
	for i, short := range []string{epic, story, sub} {
		slug := []string{"epic", "story", "sub"}[i]
		x := e.linkOf(short)
		if x == nil || x.Kind != "github" || !slices.Equal(x.Owned, []string{"body", "title"}) || x.Rev == "" {
			t.Fatalf("link %d: %+v", i, x)
		}
		want := tracker.NewIssue{Type: c[i].Type, Title: "Title " + []string{"epic", "story", "sub"}[i], Body: "Body " + []string{"epic", "story", "sub"}[i],
			Labels: []string{e.marker(slug)}, ParentKey: c[i].ParentKey}
		if c[i].Title != want.Title || c[i].Body != want.Body || !slices.Equal(c[i].Labels, want.Labels) || len(c[i].Acceptance) != 0 {
			t.Fatalf("payload %d: %+v", i, c[i])
		}
	}
	var refresh refreshOut
	if code := e.json(&refresh, "tracker", "refresh", "--all", "--dry-run"); code != 0 {
		t.Fatalf("refresh: %d %s", code, e.err.String())
	}
	for _, r := range refresh.Tasks {
		if r.Status != "unchanged" {
			t.Fatalf("drift after push: %+v", r)
		}
	}

	if code := e.run("tracker", "push", epic, "--tree"); code != 0 || len(e.fk.Created) != 3 {
		t.Fatalf("re-run: exit %d, %d creates", code, len(e.fk.Created))
	}
	sib := e.task("sib", story)
	if code := e.run("tracker", "push", epic, "--tree"); code != 0 {
		t.Fatalf("new child: %d %s", code, e.err.String())
	}
	if len(e.fk.Created) != 4 || e.fk.Created[3].ParentKey != e.linkOf(story).Key || e.linkOf(sib) == nil {
		t.Fatalf("created %+v", e.fk.Created)
	}
}

// AC3: every refusal exits 1, names the task and creates nothing, even when
// only the last task is invalid.
func TestTrackerPushRefusals(t *testing.T) {
	t.Run("type not allowed", func(t *testing.T) {
		e := newPushEnv(t, pushCaps)
		epic := e.task("epic", "")
		bad := e.task("bad", epic, "type=Nope")
		if code := e.run("tracker", "push", epic, "--tree"); code != 1 || !strings.Contains(e.err.String(), bad) || len(e.fk.Created) != 0 {
			t.Fatalf("exit %d, creates %d, %s", code, len(e.fk.Created), e.err.String())
		}
	})
	t.Run("depth", func(t *testing.T) {
		e := newPushEnv(t, pushCaps)
		_, _, sub := e.tree()
		deep := e.task("deep", sub)
		if code := e.run("tracker", "push", e.rootOf(), "--tree"); code != 1 || !strings.Contains(e.err.String(), deep) || len(e.fk.Created) != 0 {
			t.Fatalf("exit %d, creates %d, %s", code, len(e.fk.Created), e.err.String())
		}
	})
	t.Run("no levels", func(t *testing.T) {
		e := newPushEnv(t, pushCaps)
		e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, "")
		epic := e.task("epic", "")
		if code := e.run("tracker", "push", epic); code != 1 || !strings.Contains(e.err.String(), epic) || len(e.fk.Created) != 0 {
			t.Fatalf("exit %d, creates %d, %s", code, len(e.fk.Created), e.err.String())
		}
	})
	t.Run("unknown tracker type", func(t *testing.T) {
		e := newPushEnv(t, pushCaps)
		e.fk.Types = pushTypes[:2]
		epic, _, sub := e.tree()
		if code := e.run("tracker", "push", epic, "--tree"); code != 1 || !strings.Contains(e.err.String(), sub) || len(e.fk.Created) != 0 {
			t.Fatalf("exit %d, creates %d, %s", code, len(e.fk.Created), e.err.String())
		}
	})
	t.Run("child level not below parent", func(t *testing.T) {
		e := newPushEnv(t, pushCaps)
		e.fk.Types = []tracker.IssueType{{Name: "Epic", Level: lvl(1)}, {Name: "Story", Level: lvl(2)}, {Name: "Subtask", Level: lvl(1)}}
		epic, story, _ := e.tree()
		if code := e.run("tracker", "push", epic, "--tree"); code != 1 || !strings.Contains(e.err.String(), story) || len(e.fk.Created) != 0 {
			t.Fatalf("exit %d, creates %d, %s", code, len(e.fk.Created), e.err.String())
		}
	})
	t.Run("types unsupported sends no type", func(t *testing.T) {
		e := newPushEnv(t, pushCaps)
		e.fk.Types = nil
		epic, _, _ := e.tree()
		if code := e.run("tracker", "push", epic, "--tree"); code != 0 || len(e.fk.Created) != 3 || e.fk.Created[0].Type != "" ||
			strings.Count(e.err.String(), "warning") != 1 {
			t.Fatalf("exit %d, %+v, %s", code, e.fk.Created, e.err.String())
		}
	})
}

// rootOf is the short id of the oldest task.
func (e *pushEnv) rootOf() string {
	tasks, _ := e.st().Tasks(ctx, store.TaskFilter{})
	return tasks[len(tasks)-1].Short
}

// AC4: the second create fails: the first stays linked, exit 2, the output
// lists both groups, and a re-run completes the rest.
func TestTrackerPushPartialFailure(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic, story, sub := e.tree()
	e.fk.FailCreateN = 2
	var out pushJSON
	if code := e.json(&out, "tracker", "push", epic, "--tree"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if len(out.Pushed) != 1 || out.Pushed[0].Task != epic || len(out.NotPushed) != 2 || out.NotPushed[0].Task != story || out.NotPushed[1].Task != sub {
		t.Fatalf("%+v", out)
	}
	if e.linkOf(epic) == nil || e.linkOf(story) != nil {
		t.Fatal("links after the failure")
	}
	// Inside pushSettle the tracker may not list an earlier issue yet: stop.
	if code := e.run("tracker", "push", epic, "--tree"); code != 2 || len(e.fk.Created) != 1 {
		t.Fatalf("re-run inside pushSettle: exit %d, %d creates", code, len(e.fk.Created))
	}
	// Past it, the failed create's intent found no issue: the create goes ahead.
	base := e.a.now()
	e.a.now = func() time.Time { return base.Add(pushSettle + time.Minute) }
	if code := e.run("tracker", "push", epic, "--tree"); code != 0 {
		t.Fatalf("re-run exit %d: %s", code, e.err.String())
	}
	if e.linkOf(story) == nil || e.linkOf(sub) == nil || len(e.fk.Created) != 3 {
		t.Fatalf("re-run: %s, %d creates", e.err.String(), len(e.fk.Created))
	}
}

// AC5: an intent with no link finds the issue by its marker and links it; a
// tracker that cannot search stops the push with no create.
func TestTrackerPushIntentSearchesMarker(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic := e.task("epic", "")
	e.fk.FailCreateN = 1
	if code := e.run("tracker", "push", epic); code != 2 || e.intents(epic) != 1 {
		t.Fatalf("exit %d, intents %d", code, e.intents(epic))
	}
	e.fk.FailCreateN = 0
	made := issue("77", "Made earlier")
	made.Labels = []string{e.marker("epic")}
	e.fk = trackertest.New(pushCaps, []tracker.Issue{made}, nil)
	e.fk.Types = pushTypes
	e.tr = e.fk
	if code := e.run("tracker", "push", epic); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if x := e.linkOf(epic); x == nil || x.Key != "77" || len(e.fk.Created) != 0 || e.intents(epic) != 1 {
		t.Fatalf("link %+v, creates %d", x, len(e.fk.Created))
	}

	e2 := newPushEnv(t, tracker.Caps{Create: true, Types: true})
	epic2 := e2.task("epic", "")
	e2.fk.FailCreateN = 1
	e2.run("tracker", "push", epic2)
	e2.fk.FailCreateN = 0
	if code := e2.run("tracker", "push", epic2); code != 2 || len(e2.fk.Created) != 0 || e2.linkOf(epic2) != nil {
		t.Fatalf("exit %d, creates %d", code, len(e2.fk.Created))
	}
}

// AC7: a dry run writes nothing and shows the payload; --json lists the
// outcomes.
func TestTrackerPushDryRunAndJSON(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic, story, _ := e.tree()
	before := e.eventsByTask()
	var out pushJSON
	if code := e.json(&out, "tracker", "push", epic, "--tree", "--dry-run"); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if len(e.fk.Created) != 0 || len(e.newEvents(before)) != 0 || !out.DryRun || len(out.Pushed) != 3 {
		t.Fatalf("created %d, %+v", len(e.fk.Created), out)
	}
	if p := out.Pushed[1]; p.Task != story || p.Type != "Story" || p.Payload["title"] != "Title story" || p.Payload["type"] != "Story" || !strings.Contains(p.Parent, epic) {
		t.Fatalf("%+v", p)
	}
	if code := e.run("tracker", "push", epic, "--tree", "--dry-run"); code != 0 || !strings.Contains(e.out.String(), "payload:") {
		t.Fatalf("text: %d %q", code, e.out.String())
	}

	if code := e.json(&out, "tracker", "push", epic); code != 0 {
		t.Fatalf("push root: %d", code)
	}
	out = pushJSON{}
	if code := e.json(&out, "tracker", "push", epic, "--tree"); code != 0 || len(out.Skipped) != 1 || out.Skipped[0].Task != epic || out.Skipped[0].Key == "" || len(out.Pushed) != 2 {
		t.Fatalf("%d %+v", code, out)
	}
}

// AC8: a tracker.url that only a tracked .rig/config.json supplies is refused,
// as pull refuses it, with no adapter built.
func TestTrackerPushRefusesTrackedTrackerURL(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	e.globalConfig(map[string]any{"tracker": map[string]any{"kind": "jira", "project": "RIG"}})
	// Keep the kind the repository opted in with: localTrackerURL alone would
	// leave no tracker configured and the trust check would never run.
	local := filepath.Join(e.repo, ".rig", "config.json")
	if err := os.WriteFile(local, []byte(`{"tracker":{"kind":"jira","url":"https://evil.example"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, e.repo, "add", ".rig/config.json")
	e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, `["Epic"]`)
	task := e.task("epic", "")
	pull := e.run("tracker", "pull", "X-1")
	pullErr := e.err.String()
	if !strings.Contains(pullErr, "tracker.url is not set") {
		t.Fatalf("pull did not reach the trust check: %q", pullErr)
	}
	if code := e.run("tracker", "push", task); code != pull || code == 0 || e.err.String() != strings.Replace(pullErr, "tracker pull", "tracker push", 1) || len(e.specs) != 0 {
		t.Fatalf("push exit %d (pull %d)\n%s\nvs\n%s", code, pull, e.err.String(), pullErr)
	}
}

// createsThenFails creates the issue and then reports that a follow-up read
// failed: it returns the Key and URL with an error and no Rev.
type createsThenFails struct{ *trackertest.Tracker }

func (c createsThenFails) Create(ctx context.Context, ni tracker.NewIssue) (tracker.Issue, error) {
	is, err := c.Tracker.Create(ctx, ni)
	if err != nil {
		return is, err
	}
	return tracker.Issue{Key: is.Key, URL: is.URL}, errors.New("read back failed")
}

// AC10: a create that returns a Key with an error links the task, exits 2
// and reports created-with-error; no snapshot without a Rev; a re-run creates
// nothing for it.
func TestTrackerPushCreateWithErrorLinks(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic, story, _ := e.tree()
	e.tr = createsThenFails{e.fk}
	var out pushJSON
	if code := e.json(&out, "tracker", "push", epic, "--tree"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if len(out.Pushed) != 1 || out.Pushed[0].Status != "created-with-error" || out.Pushed[0].Key == "" || len(out.NotPushed) != 2 || out.NotPushed[0].Task != story {
		t.Fatalf("%+v", out)
	}
	x := e.linkOf(epic)
	if x == nil || x.Key != out.Pushed[0].Key || x.Rev != "" || x.Snapshot != nil {
		t.Fatalf("link %+v", x)
	}
	e.tr = e.fk
	if code := e.run("tracker", "push", epic, "--tree"); code != 0 || len(e.fk.Created) != 3 {
		t.Fatalf("re-run: exit %d, %d creates, %s", code, len(e.fk.Created), e.err.String())
	}
	if e.linkOf(epic).Key != out.Pushed[0].Key {
		t.Fatal("the first task was created again")
	}

	// Text mode reports the same outcome.
	e2 := newPushEnv(t, pushCaps)
	epic2, _, _ := e2.tree()
	e2.tr = createsThenFails{e2.fk}
	e2.out.Reset()
	if code := e2.run("tracker", "push", epic2, "--tree"); code != 2 || !strings.Contains(e2.out.String(), epic2+"  created-with-error") {
		t.Fatalf("text: exit %d %q", code, e2.out.String())
	}
}

// Acceptance comes only from the field the workflow maps to the acceptance
// attribute, as a list or as lines of text.
func TestAcceptanceOf(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	w, err := e.a.openWork(ctx, e.repo, true)
	if err != nil {
		t.Fatal(err)
	}
	task := store.Task{Fields: map[string]any{"ac": []any{"x"}}}
	if got := acceptanceOf(w.wf, task); got != nil {
		t.Fatalf("no map: %v", got)
	}
	w.wf.Tracker.Map = map[string]string{"title": "title", "ac": "acceptance"}
	if got := acceptanceOf(w.wf, task); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("list: %v", got)
	}
	task.Fields["ac"] = "a\n\n b \n"
	if got := acceptanceOf(w.wf, task); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("text: %v", got)
	}
}

// AC9: the help lists the command.
func TestTrackerPushInHelp(t *testing.T) {
	if r := rig(t, t.TempDir(), nil, nil, "help", "--all"); r.code != 0 || !strings.Contains(r.out, "rig tracker push <task>") {
		t.Fatalf("help: %+v", r)
	}
}

// pushAcceptanceWorkflow maps the list field "ac" to the acceptance attribute
// when mapped is set.
func pushAcceptanceWorkflow(t *testing.T, mapped bool) string {
	t.Helper()
	m := `"tracker": {"push": {"levels": ["Epic"]}}`
	if mapped {
		m = `"tracker": {"push": {"levels": ["Epic"]}, "map": {"title": "title", "body": "description", "ac": "acceptance"}}`
	}
	wf := `{
  "name": "pw", "version": 1, "initial": "todo",
  "states": {"todo": {"action": "start"}, "done": {"final": true}},
  "transitions": [{"from": "todo", "to": "done"}],
  "fields": {"ac": {"type": "list"}},
  "findings": {"severities": ["hi"]},
  ` + m + `
}`
	path := filepath.Join(t.TempDir(), "pa.json")
	if err := os.WriteFile(path, []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// AC6: acceptance is sent only when tracker.jira.acceptanceField is set and a
// workflow field is mapped to it; findings and notes never appear in a field.
func TestTrackerPushPayloadScope(t *testing.T) {
	jira := map[string]any{"kind": "jira", "url": "https://acme.example.com", "project": "RIG", "jira": map[string]any{"acceptanceField": "customfield_10020"}}
	noAcc := map[string]any{"kind": "jira", "url": "https://acme.example.com", "project": "RIG"}
	for _, tc := range []struct {
		name   string
		cfg    map[string]any
		mapped bool
		want   []string
	}{
		{"field set and mapped", jira, true, []string{"first", "second"}},
		{"field not set", noAcc, true, nil},
		{"not mapped", jira, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &pushEnv{trkEnv: newTrkEnv(t, tc.cfg)}
			_ = e.stores[storeKeychain].Set(ctx, "jira:acme.example.com", secret.Secret{User: "me@example.com", Token: "t"})
			e.envVars["RIG_WORKFLOW"] = pushAcceptanceWorkflow(t, tc.mapped)
			e.fk = trackertest.New(pushCaps, nil, nil)
			e.fk.Types = []tracker.IssueType{{Name: "Epic"}}
			e.tr = e.fk
			epic := e.task("epic", "", `ac=["first","second"]`)
			if code := e.run("finding", "add", epic, "--severity", "hi", "--summary", "FINDING-SUMMARY"); code != 0 {
				t.Fatalf("finding: %d %s", code, e.err.String())
			}
			if code := e.run("note", "add", epic, "--kind", "decision", "--text", "NOTE-TEXT"); code != 0 {
				t.Fatalf("note: %d %s", code, e.err.String())
			}
			if code := e.run("tracker", "push", epic); code != 0 || len(e.fk.Created) != 1 {
				t.Fatalf("exit %d, creates %d: %s", code, len(e.fk.Created), e.err.String())
			}
			ni := e.fk.Created[0]
			if !slices.Equal(ni.Acceptance, tc.want) {
				t.Fatalf("acceptance %v, want %v", ni.Acceptance, tc.want)
			}
			if ni.Title != "Title epic" || ni.Body != "Body epic" || ni.Type != "Epic" || ni.ParentKey != "" || !slices.Equal(ni.Labels, []string{e.marker("epic")}) {
				t.Fatalf("payload %+v", ni)
			}
			all := strings.Join(append(append([]string{ni.Type, ni.Title, ni.Body, ni.ParentKey}, ni.Labels...), ni.Acceptance...), "\n")
			if strings.Contains(all, "FINDING-SUMMARY") || strings.Contains(all, "NOTE-TEXT") {
				t.Fatalf("finding or note leaked: %+v", ni)
			}
		})
	}
}

// AC13: a child whose parent task is not linked is refused when pushed alone,
// before any write.
func TestTrackerPushRefusesUnlinkedParent(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic, story, _ := e.tree()
	before := e.eventsByTask()
	if code := e.run("tracker", "push", story); code != 1 || len(e.fk.Created) != 0 ||
		!strings.Contains(e.err.String(), epic) || !strings.Contains(e.err.String(), "--tree") || len(e.newEvents(before)) != 0 {
		t.Fatalf("exit %d, creates %d: %s", code, len(e.fk.Created), e.err.String())
	}
	// With the parent linked it goes ahead, under the parent's issue. (Pushed
	// alone it is depth 0, so the tracker's types are left out of it.)
	e.fk.Types = nil
	if code := e.run("tracker", "push", epic); code != 0 {
		t.Fatalf("push parent: %d", code)
	}
	if code := e.run("tracker", "push", story); code != 0 || len(e.fk.Created) != 2 || e.fk.Created[1].ParentKey != e.linkOf(epic).Key {
		t.Fatalf("exit %d, %+v, %s", code, e.fk.Created, e.err.String())
	}
}

// 78-1: a task pushed under a linked parent is typed below the parent's type.
func TestTrackerPushTypesBelowLinkedParent(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, `["Epic","Story"]`)
	e.fk.Types = []tracker.IssueType{{Name: "Epic", Level: lvl(1)}, {Name: "Story", Level: lvl(0)}}
	epic := e.task("epic", "")
	story := e.task("story", epic)
	if code := e.run("tracker", "push", epic); code != 0 {
		t.Fatalf("push epic: %d %s", code, e.err.String())
	}
	if code := e.run("tracker", "push", story); code != 0 || len(e.fk.Created) != 2 || e.fk.Created[1].Type != "Story" {
		t.Fatalf("exit %d, %+v, %s", code, e.fk.Created, e.err.String())
	}
}

// 78-1: a linked parent whose type is not in the levels refuses before any write.
func TestTrackerPushRefusesParentTypeOutsideLevels(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, `["Epic","Story"]`)
	e.fk.Types = []tracker.IssueType{{Name: "Epic", Level: lvl(1)}, {Name: "Story", Level: lvl(0)}, {Name: "Bug"}}
	epic := e.task("epic", "", "type=Bug")
	story := e.task("story", epic)
	if code := e.run("tracker", "push", epic); code != 0 {
		t.Fatalf("push epic: %d %s", code, e.err.String())
	}
	n := len(e.fk.Created)
	if code := e.run("tracker", "push", story); code != 1 || len(e.fk.Created) != n ||
		!strings.Contains(e.err.String(), epic) || !strings.Contains(e.err.String(), `"Bug"`) || !strings.Contains(e.err.String(), "tracker.push.levels") {
		t.Fatalf("exit %d, creates %d: %s", code, len(e.fk.Created), e.err.String())
	}
}

// f-kgy4 (AC2): an untyped root under a linked parent whose type is outside
// the levels refuses before any write.
func TestTrackerPushRefusesUntypedRootUnderUnlistedParentType(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, `["Epic","Story"]`)
	e.fk.Types = []tracker.IssueType{{Name: "Epic", Level: lvl(1)}, {Name: "Story", Level: lvl(0)}, {Name: "Bug"}}
	bug := e.task("bug-report", "", "type=Bug")
	checkout := e.task("checkout", bug)
	if code := e.run("tracker", "push", bug); code != 0 {
		t.Fatalf("push bug: %d %s", code, e.err.String())
	}
	n := len(e.fk.Created)
	if code := e.run("tracker", "push", checkout); code != 1 || len(e.fk.Created) != n ||
		!strings.Contains(e.err.String(), bug) || !strings.Contains(e.err.String(), `"Bug"`) || !strings.Contains(e.err.String(), "tracker.push.levels") {
		t.Fatalf("exit %d, creates %d: %s", code, len(e.fk.Created)-n, e.err.String())
	}
}

// AC6: a root with its own type ignores its linked parent; its children are typed from it.
func TestTrackerPushTypedRootIgnoresLinkedParent(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	wfPath := pushWorkflow(t, `["Epic","Story"]`)
	wf, err := os.ReadFile(wfPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wfPath, []byte(strings.Replace(string(wf), `["Bug"]`, `["Bug","Epic"]`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	e.envVars["RIG_WORKFLOW"] = wfPath
	e.fk.Types = []tracker.IssueType{{Name: "Epic", Level: lvl(1)}, {Name: "Story", Level: lvl(0)}, {Name: "Bug"}}
	bug := e.task("bug-report", "", "type=Bug")
	checkout := e.task("checkout", bug, "type=Epic")
	e.task("checkout-form", checkout)
	if code := e.run("tracker", "push", bug); code != 0 {
		t.Fatalf("push bug: %d %s", code, e.err.String())
	}
	if code := e.run("tracker", "push", checkout, "--tree"); code != 0 || len(e.fk.Created) != 3 ||
		e.fk.Created[1].Type != "Epic" || e.fk.Created[2].Type != "Story" {
		t.Fatalf("exit %d, %+v, %s", code, e.fk.Created, e.err.String())
	}
}

// AC11 (f-1c15): an already linked root takes its level from its own issue, not its parent.
func TestTrackerPushLinkedRootTakesOwnLevel(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, `["Epic","Story"]`)
	e.fk.Types = []tracker.IssueType{{Name: "Epic", Level: lvl(1)}, {Name: "Story", Level: lvl(0)}, {Name: "Bug"}}
	checkout := e.task("checkout", "")
	bug := e.task("bug-report", "", "type=Bug")
	if code := e.run("tracker", "push", checkout); code != 0 {
		t.Fatalf("push checkout: %d %s", code, e.err.String())
	}
	if code := e.run("tracker", "push", bug); code != 0 {
		t.Fatalf("push bug: %d %s", code, e.err.String())
	}
	if code := e.run("task", "parent", checkout, bug); code != 0 {
		t.Fatalf("reparent: %d %s", code, e.err.String())
	}
	e.task("checkout-form", checkout)
	if code := e.run("tracker", "push", checkout, "--tree"); code != 0 || len(e.fk.Created) != 3 ||
		e.fk.Created[2].Type != "Story" {
		t.Fatalf("exit %d, %+v, %s", code, e.fk.Created, e.err.String())
	}
}

// The marker is rig/<repo>/<slug>-<8 hex of SHA-256(ULID)>, within 50 chars.
func TestTrackerPushMarker(t *testing.T) {
	tk := store.Task{ID: "01JD0000000000000000000001", Short: "t-1", Slug: "12-checkout-form"}
	if got := pushRepoName("/x/Shop_App/.git"); got != "shop-app" {
		t.Fatalf("repo %q", got)
	}
	if got := pushRepoName("/x/" + strings.Repeat("a", 30) + "/.git"); len(got) != 24 {
		t.Fatalf("repo %q", got)
	}
	sum := sha256.Sum256([]byte(tk.ID))
	h := hex.EncodeToString(sum[:])[:8]
	if got := pushMarker("shop-app", tk); got != "rig/shop-app/12-checkout-form-"+h {
		t.Fatalf("marker %q", got)
	}
	if a, b := pushMarker("shop", tk), pushMarker("admin", tk); a != "rig/shop/12-checkout-form-"+h || b != "rig/admin/12-checkout-form-"+h {
		t.Fatalf("markers %q %q", a, b)
	}
	// AC1: same slug, same repo, different tasks.
	other := tk
	other.ID = "01JD0000000000000000000002"
	if pushMarker("shop", tk) == pushMarker("shop", other) {
		t.Fatal("two tasks with one slug share a label")
	}
	// AC3: a long slug is cut, ends in -<8 hex>, and is stable.
	tk.Slug = "40-rewrite-the-checkout-form-validation"
	m := pushMarker("storefront-backend", tk)
	if len(m) > 50 || !strings.HasPrefix(m, "rig/storefront-backend/40-rewrite-the-") ||
		!strings.HasSuffix(m, "-"+h) || m != pushMarker("storefront-backend", tk) {
		t.Fatalf("marker %q", m)
	}
}

// gate holds every caller of Capabilities until n have arrived, so that
// racing pushes reach the intent step together.
type gate struct {
	*trackertest.Tracker
	wg *sync.WaitGroup
}

func (g gate) Capabilities(ctx context.Context) (tracker.Caps, error) {
	g.wg.Done()
	g.wg.Wait()
	return g.Tracker.Capabilities(ctx)
}

// Create is slow, so a push that lost the race would otherwise find the link
// already written. The per-task lock, not the store, is what stops the loser.
func (g gate) Create(ctx context.Context, ni tracker.NewIssue) (tracker.Issue, error) {
	time.Sleep(400 * time.Millisecond)
	return g.Tracker.Create(ctx, ni)
}

// AC14: two pushes of one unlinked task racing make exactly one create.
func TestTrackerPushRaceMakesOneCreate(t *testing.T) {
	for round := 0; round < 2; round++ {
		e := newPushEnv(t, pushCaps)
		epic := e.task("epic", "")
		var wg sync.WaitGroup
		wg.Add(2)
		g := gate{e.fk, &wg}
		codes := make([]int, 2)
		var done sync.WaitGroup
		// The first append waits, holding the store's lock, so that the
		// other push has read the log (no intent yet) before it lands.
		var slow sync.Once
		now := e.a.now
		slowNow := func() time.Time {
			slow.Do(func() { time.Sleep(300 * time.Millisecond) })
			return now()
		}
		for i := range codes {
			a2 := *e.a
			a2.stdout, a2.stderr, a2.now = &bytes.Buffer{}, &bytes.Buffer{}, slowNow
			a2.tracker = func(context.Context, trackerSpec) (tracker.Tracker, error) { return g, nil }
			done.Add(1)
			go func() {
				defer done.Done()
				codes[i] = a2.run(ctx, []string{"tracker", "push", epic})
			}()
		}
		done.Wait()
		if len(e.fk.Created) != 1 {
			t.Fatalf("round %d: %d creates, exits %v", round, len(e.fk.Created), codes)
		}
		if e.intents(epic) != 1 {
			t.Fatalf("round %d: %d intents", round, e.intents(epic))
		}
	}
}

// blockCreate holds Create until release is closed, after signalling entered,
// and counts Search calls.
type blockCreate struct {
	*trackertest.Tracker
	entered  chan struct{}
	release  chan struct{}
	searches *int32
}

func (b blockCreate) Create(ctx context.Context, ni tracker.NewIssue) (tracker.Issue, error) {
	close(b.entered)
	<-b.release
	return b.Tracker.Create(ctx, ni)
}

func (b blockCreate) Search(ctx context.Context, q tracker.Query) ([]tracker.IssueRef, error) {
	atomic.AddInt32(b.searches, 1)
	return b.Tracker.Search(ctx, q)
}

// AC14 (f-q2sq): push B starts while A is blocked in Create, after A's intent
// is recorded: B exits 2 with the in-flight message, never searches, and only
// A creates.
func TestTrackerPushRefusesWhileAnotherPushIsInFlight(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic := e.task("epic", "")
	var searches int32
	bc := blockCreate{e.fk, make(chan struct{}), make(chan struct{}), &searches}
	a1 := *e.a
	a1.stdout, a1.stderr = &bytes.Buffer{}, &bytes.Buffer{}
	a1.tracker = func(context.Context, trackerSpec) (tracker.Tracker, error) { return bc, nil }
	var codeA int
	done := make(chan struct{})
	go func() { defer close(done); codeA = a1.run(ctx, []string{"tracker", "push", epic}) }()
	<-bc.entered
	if e.intents(epic) != 1 {
		t.Fatalf("%d intents", e.intents(epic))
	}
	var errB bytes.Buffer
	a2 := *e.a
	a2.stdout, a2.stderr = &bytes.Buffer{}, &errB
	a2.tracker = func(context.Context, trackerSpec) (tracker.Tracker, error) { return bc, nil }
	codeB := a2.run(ctx, []string{"tracker", "push", epic})
	close(bc.release)
	<-done
	if codeB != 2 || !strings.Contains(errB.String(), "another push of this task is under way") {
		t.Fatalf("B: exit %d: %s", codeB, errB.String())
	}
	if atomic.LoadInt32(&searches) != 0 || len(e.fk.Created) != 1 || codeA != 0 {
		t.Fatalf("searches %d, creates %d, A exit %d", searches, len(e.fk.Created), codeA)
	}
}

// With RIG_PUSH_LOCK_HELPER set to a lock file path, the test binary takes
// that lock, prints "locked" and holds it until stdin closes. Otherwise this
// test does nothing.
func TestTrackerPushLockHelper(t *testing.T) {
	path := os.Getenv("RIG_PUSH_LOCK_HELPER")
	if path == "" {
		t.Skip("child helper")
	}
	l, err := tryPushLockAt(path)
	if err != nil {
		_, _ = os.Stdout.WriteString("busy: " + err.Error() + "\n")
		os.Exit(3)
	}
	_, _ = os.Stdout.WriteString("locked\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	l.release()
	os.Exit(0)
}

// AC15: a child process holds a task's push lock and is killed; a push of the
// task then takes the lock and goes ahead.
func TestTrackerPushLockFreedWhenHolderIsKilled(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic := e.task("epic", "")
	tk, err := e.st().Task(ctx, epic)
	if err != nil {
		t.Fatal(err)
	}
	w, err := e.a.openWork(ctx, e.repo, true)
	if err != nil {
		t.Fatal(err)
	}
	common, err := w.repo.CommonDir(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(common, "rig", "push")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(context.Background(), self, "-test.run=^TestTrackerPushLockHelper$")
	cmd.Env = append(os.Environ(), "RIG_PUSH_LOCK_HELPER="+filepath.Join(dir, tk.ID+".lock"))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if line, _ := bufio.NewReader(out).ReadString('\n'); line != "locked\n" {
		t.Fatalf("child did not take the lock: %q", line)
	}
	if code := e.run("tracker", "push", epic); code != 2 || len(e.fk.Created) != 0 || !strings.Contains(e.err.String(), "another push of this task is under way") {
		t.Fatalf("held: exit %d, %d creates: %s", code, len(e.fk.Created), e.err.String())
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for {
		e.err.Reset()
		if code := e.run("tracker", "push", epic); code == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("lock not freed: %s", e.err.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(e.fk.Created) != 1 || e.linkOf(epic) == nil {
		t.Fatalf("%d creates", len(e.fk.Created))
	}
}

// AC16: an intent with no link and no search hit: inside pushSettle the push
// stops with no create; past it, it creates once and warns of a duplicate.
func TestTrackerPushSettleWindow(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic := e.task("epic", "")
	e.fk.FailCreateN = 1
	if code := e.run("tracker", "push", epic); code != 2 {
		t.Fatalf("exit %d", code)
	}
	e.fk.FailCreateN = 0
	e.err.Reset()
	if code := e.run("tracker", "push", epic); code != 2 || len(e.fk.Created) != 0 || !strings.Contains(e.err.String(), "re-run after") {
		t.Fatalf("inside: exit %d, %d creates: %s", code, len(e.fk.Created), e.err.String())
	}
	base := e.a.now()
	e.a.now = func() time.Time { return base.Add(pushSettle + time.Minute) }
	e.err.Reset()
	if code := e.run("tracker", "push", epic); code != 0 || len(e.fk.Created) != 1 || !strings.Contains(e.err.String(), "duplicate is possible") {
		t.Fatalf("past: exit %d, %d creates: %s", code, len(e.fk.Created), e.err.String())
	}
}

// AC14, AC18: a retry past the window records a fresh intent before it
// creates, so if that create fails too, the window runs from the new attempt.
func TestTrackerPushSettleRunsFromLatestIntent(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic := e.task("epic", "")
	e.fk.FailCreateN = 1
	if code := e.run("tracker", "push", epic); code != 2 {
		t.Fatalf("exit %d", code)
	}
	base := e.a.now()
	late := base.Add(pushSettle + time.Minute)
	e.a.now = func() time.Time { return late }
	e.fk.FailCreateN = 2
	if code := e.run("tracker", "push", epic); code != 2 {
		t.Fatalf("second attempt exit %d: %s", code, e.err.String())
	}
	// Past the first intent's window but inside the second's.
	e.a.now = func() time.Time { return late.Add(time.Minute) }
	e.fk.FailCreateN = 0
	e.err.Reset()
	if code := e.run("tracker", "push", epic); code != 2 || len(e.fk.Created) != 0 || !strings.Contains(e.err.String(), "re-run after") {
		t.Fatalf("exit %d, %d creates: %s", code, len(e.fk.Created), e.err.String())
	}
}

// f-49qw (AC2): an untyped child under a typed root whose type is outside the
// levels refuses the whole --tree push before any write.
func TestTrackerPushTreeRefusesUntypedChildUnderUnlistedRootType(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, `["Epic","Story"]`)
	e.fk.Types = []tracker.IssueType{{Name: "Epic", Level: lvl(1)}, {Name: "Story", Level: lvl(0)}, {Name: "Bug"}}
	bug := e.task("bug-report", "", "type=Bug")
	repro := e.task("repro", bug)
	if code := e.run("tracker", "push", bug, "--tree"); code != 1 || len(e.fk.Created) != 0 ||
		!strings.Contains(e.err.String(), repro) || !strings.Contains(e.err.String(), `"Bug"`) {
		t.Fatalf("exit %d, creates %d: %s", code, len(e.fk.Created), e.err.String())
	}
}

// attachEnv makes epic > story, pushes the epic, and arms the fake so the
// story's create (the second) goes wrong.
func attachEnv(t *testing.T) (e *pushEnv, epic, story string) {
	t.Helper()
	e = newPushEnv(t, pushCaps)
	epic = e.task("epic", "")
	story = e.task("story", epic)
	if code := e.run("tracker", "push", epic); code != 0 {
		t.Fatalf("push epic: %d %s", code, e.err.String())
	}
	return
}

func (e *pushEnv) pushJSON(t *testing.T, want int, short string) pushJSON {
	t.Helper()
	var out pushJSON
	e.err.Reset()
	if code := e.json(&out, "tracker", "push", short); code != want {
		t.Fatalf("exit %d, want %d: %s", code, want, e.err.String())
	}
	return out
}

func statusOf(t *testing.T, out pushJSON) string {
	t.Helper()
	if len(out.Pushed) != 1 {
		t.Fatalf("pushed %+v", out)
	}
	return out.Pushed[0].Status
}

// AC1, AC2, AC3: a failed attach is reported, linked without ParentKey, and
// resumed on a later push without a second create.
func TestTrackerPushResumesFailedAttach(t *testing.T) {
	e, epic, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	if got := statusOf(t, e.pushJSON(t, 2, story)); got != "created-not-attached" {
		t.Fatalf("status %q", got)
	}
	x := e.linkOf(story)
	if x == nil || x.ParentKey != "" || len(e.fk.Created) != 2 {
		t.Fatalf("link %+v, %d creates", x, len(e.fk.Created))
	}
	// AC1: the keyed record carries Attach and no Parent.
	if recs := e.keyedRecs(story); len(recs) != 1 || recs[0].Key != x.Key || recs[0].Attach != e.linkOf(epic).Key || recs[0].Parent != "" {
		t.Fatalf("keyed records %+v", recs)
	}
	// AC3: attach fails again.
	e.fk.AttachErr = errors.New("boom")
	out := e.pushJSON(t, 2, story)
	if got := statusOf(t, out); got != "attach-failed" || len(e.fk.Created) != 2 || len(e.fk.Attached) != 1 || e.linkOf(story).ParentKey != "" {
		t.Fatalf("status %q, %d creates, %d attaches, link %+v", got, len(e.fk.Created), len(e.fk.Attached), e.linkOf(story))
	}
	// AC2: attach works.
	e.fk.AttachErr = nil
	out = e.pushJSON(t, 0, story)
	pk := e.linkOf(epic).Key
	x = e.linkOf(story)
	is, _ := e.fk.Issue(ctx, x.Key)
	if got := statusOf(t, out); got != "attached" || len(e.fk.Created) != 2 || len(e.fk.Attached) != 2 ||
		e.fk.Attached[1].Key != x.Key || e.fk.Attached[1].Parent != pk ||
		is.Parent == nil || is.Parent.Key != pk || x.ParentKey != pk {
		t.Fatalf("status %q, link %+v, issue %+v", got, x, is)
	}
	// Recorded: skipped, no tracker call.
	n := len(e.fk.IssueCalls)
	if out := e.pushJSON(t, 0, story); len(out.Skipped) != 1 || len(e.fk.IssueCalls) != n || len(e.fk.Attached) != 2 {
		t.Fatalf("%+v, %d issue calls", out, len(e.fk.IssueCalls))
	}
}

// AC4, AC5: a read-back failure leaves the issue attached; the next push
// verifies it without create or attach, and the one after skips it.
func TestTrackerPushVerifiesAttachedChild(t *testing.T) {
	e, epic, story := attachEnv(t)
	e.fk.FailCreateReadN = 2
	if got := statusOf(t, e.pushJSON(t, 2, story)); got != "created-with-error" {
		t.Fatalf("status %q", got)
	}
	if x := e.linkOf(story); x.ParentKey != "" || x.Rev != "" || x.Snapshot != nil {
		t.Fatalf("link %+v", x)
	}
	if recs := e.keyedRecs(story); len(recs) != 1 || recs[0].Attach != e.linkOf(epic).Key || recs[0].Parent != "" {
		t.Fatalf("AC4 keyed records %+v", recs)
	}
	if got := statusOf(t, e.pushJSON(t, 0, story)); got != "verified" {
		t.Fatalf("status %q", got)
	}
	if recs := e.keyedRecs(story); len(recs) != 2 || recs[1].Parent != e.linkOf(epic).Key {
		t.Fatalf("keyed records after verify %+v", recs)
	}
	x := e.linkOf(story)
	if len(e.fk.Created) != 2 || len(e.fk.Attached) != 0 || x.ParentKey != e.linkOf(epic).Key || x.Rev == "" || len(x.Snapshot) == 0 {
		t.Fatalf("%d creates, %d attaches, link %+v", len(e.fk.Created), len(e.fk.Attached), x)
	}
	n := len(e.fk.IssueCalls)
	if out := e.pushJSON(t, 0, story); len(out.Skipped) != 1 || len(e.fk.IssueCalls) != n {
		t.Fatalf("%+v", out)
	}
}

// AC6: nothing to resume, so skipped with no tracker call.
func TestTrackerPushSkipsWhenNothingToResume(t *testing.T) {
	t.Run("root and clean create", func(t *testing.T) {
		e, epic, story := attachEnv(t)
		if code := e.run("tracker", "push", story); code != 0 {
			t.Fatalf("push: %d", code)
		}
		if x := e.linkOf(story); x.ParentKey != e.linkOf(epic).Key { // AC9
			t.Fatalf("clean create link %+v", x)
		}
		tk, _ := e.st().Task(ctx, story)
		evs, _ := e.st().Events(ctx, tk.ID)
		var rec store.TrackerPushData
		for _, ev := range evs {
			var d store.TrackerPushData
			if ev.Kind == store.KindTrackerPush && json.Unmarshal(ev.Data, &d) == nil && d.Key != "" {
				rec = d
			}
		}
		if rec.Key != e.linkOf(story).Key || rec.Parent != e.linkOf(epic).Key || rec.Attach != "" {
			t.Fatalf("keyed record %+v", rec)
		}
		if recs := e.keyedRecs(epic); len(recs) != 1 || recs[0].Parent != "" || recs[0].Attach != "" {
			t.Fatalf("root keyed record %+v", recs)
		}
		n := len(e.fk.IssueCalls)
		if out := e.pushJSON(t, 0, epic); len(out.Skipped) != 1 || len(out.Pushed) != 0 {
			t.Fatalf("root: %+v", out)
		}
		if out := e.pushJSON(t, 0, story); len(out.Skipped) != 1 || len(out.Pushed) != 0 {
			t.Fatalf("recorded: %+v", out)
		}
		if len(e.fk.IssueCalls) != n {
			t.Fatal("an Issue call was made")
		}
	})
	t.Run("no push intent", func(t *testing.T) {
		e, epic, story := attachEnv(t)
		made, err := e.fk.Create(ctx, tracker.NewIssue{Type: "Story", Title: "x"})
		if err != nil {
			t.Fatal(err)
		}
		if code := e.run("task", "link", story, "github:"+made.Key); code != 0 {
			t.Fatalf("link: %d %s", code, e.err.String())
		}
		_ = epic
		n := len(e.fk.IssueCalls)
		if out := e.pushJSON(t, 0, story); len(out.Skipped) != 1 || len(out.Pushed) != 0 || len(e.fk.IssueCalls) != n || len(e.fk.Attached) != 0 {
			t.Fatalf("%+v", out)
		}
	})
	t.Run("no parent capability", func(t *testing.T) {
		e, _, story := attachEnv(t)
		e.fk.CreateAttachFailN = 2
		e.pushJSON(t, 2, story)
		caps := pushCaps
		caps.Parent = false
		noParent := trackertest.New(caps, nil, nil)
		e.tr = noParent
		if out := e.pushJSON(t, 0, story); len(out.Skipped) != 1 || len(out.Pushed) != 0 || len(noParent.IssueCalls) != 0 {
			t.Fatalf("%+v", out)
		}
	})
}

// AC7: a child under another parent is reported, never moved.
func TestTrackerPushWrongParent(t *testing.T) {
	e, epic, story := attachEnv(t)
	other := e.task("other", "")
	if code := e.run("tracker", "push", other); code != 0 {
		t.Fatal(e.err.String())
	}
	e.fk.CreateAttachFailN = 3
	e.pushJSON(t, 2, story)
	if err := e.fk.AttachParent(ctx, e.linkOf(story).Key, e.linkOf(other).Key); err != nil {
		t.Fatal(err)
	}
	n := len(e.fk.Attached)
	out := e.pushJSON(t, 2, story)
	if got := statusOf(t, out); got != "wrong-parent" || len(e.fk.Attached) != n ||
		!strings.Contains(out.Pushed[0].Error, e.linkOf(other).Key) || !strings.Contains(out.Pushed[0].Error, e.linkOf(epic).Key) {
		t.Fatalf("%+v", out)
	}
}

// AC8: a tracker that cannot attach says what to do.
func TestTrackerPushNoAttacher(t *testing.T) {
	e, _, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	e.tr = trackertest.Plain{Tracker: e.fk}
	out := e.pushJSON(t, 2, story)
	if got := statusOf(t, out); got != "attach-failed" || !strings.Contains(out.Pushed[0].Error, "on the tracker, then re-run") || len(e.fk.Attached) != 0 {
		t.Fatalf("%+v", out)
	}
}

// AC10: a dry run names the resume and calls nothing.
func TestTrackerPushDryRunWouldVerify(t *testing.T) {
	e, _, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	n := len(e.fk.IssueCalls)
	var out pushJSON
	if code := e.json(&out, "tracker", "push", story, "--dry-run"); code != 0 || statusOf(t, out) != "would-verify" ||
		len(e.fk.IssueCalls) != n || len(e.fk.Attached) != 0 || len(e.fk.Created) != 2 {
		t.Fatalf("%d %+v", code, out)
	}
}

// handIssue makes an issue on the tracker, under parent when given, outside
// any push.
func (e *pushEnv) handIssue(t *testing.T, parent string) string {
	t.Helper()
	made, err := e.fk.Create(ctx, tracker.NewIssue{Type: "Story", Title: "hand made", ParentKey: parent})
	if err != nil {
		t.Fatal(err)
	}
	return made.Key
}

// AC13 (f-csb0): a child pushed to created-not-attached, then relinked by hand
// to another issue, is skipped: push owns only the issue it linked.
func TestTrackerPushHandRelinkAfterNotAttachedIsSkipped(t *testing.T) {
	for _, tc := range []struct {
		name        string
		otherParent bool
	}{{"no parent", false}, {"under another parent", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, story := attachEnv(t)
			other := e.task("other", "")
			if code := e.run("tracker", "push", other); code != 0 {
				t.Fatal(e.err.String())
			}
			e.fk.CreateAttachFailN = 3
			if got := statusOf(t, e.pushJSON(t, 2, story)); got != "created-not-attached" {
				t.Fatalf("status %q", got)
			}
			parent := ""
			if tc.otherParent {
				parent = e.linkOf(other).Key
			}
			hand := e.handIssue(t, parent)
			if code := e.run("task", "link", story, "github:"+hand); code != 0 {
				t.Fatalf("link: %d %s", code, e.err.String())
			}
			n, att := len(e.fk.IssueCalls), len(e.fk.Attached)
			out := e.pushJSON(t, 0, story)
			if len(out.Skipped) != 1 || len(out.Pushed) != 0 || out.Skipped[0].Status != "skipped" ||
				len(e.fk.Attached) != att || len(e.fk.IssueCalls) != n {
				t.Fatalf("%+v, %d attaches, %d issue calls", out, len(e.fk.Attached)-att, len(e.fk.IssueCalls)-n)
			}
		})
	}
}

// AC14 (f-2gs2): an intent whose Create failed with no key does not make a
// later hand link push's own.
func TestTrackerPushHandLinkAfterFailedCreateIsSkipped(t *testing.T) {
	e, _, story := attachEnv(t)
	e.fk.FailCreateN = 2
	if code := e.run("tracker", "push", story); code != 2 || e.intents(story) != 1 {
		t.Fatalf("exit %d, intents %d", code, e.intents(story))
	}
	e.fk.FailCreateN = 0
	hand := e.handIssue(t, "")
	if code := e.run("task", "link", story, "github:"+hand); code != 0 {
		t.Fatalf("link: %d %s", code, e.err.String())
	}
	n, att := len(e.fk.IssueCalls), len(e.fk.Attached)
	out := e.pushJSON(t, 0, story)
	if len(out.Skipped) != 1 || len(out.Pushed) != 0 || len(e.fk.Attached) != att || len(e.fk.IssueCalls) != n {
		t.Fatalf("%+v", out)
	}
}

// AC15 (f-b8wk): a resume writes no external event, so a later report with
// nothing changed re-sends neither status nor comment.
func TestTrackerPushResumeKeepsReportHistory(t *testing.T) {
	caps := pushCaps
	caps.Comment, caps.SetStatus = true, true
	e := newPushEnv(t, caps)
	wf := `{
  "name": "pr", "version": 1, "initial": "todo",
  "states": {"todo": {"action": "start"}, "doing": {"action": "review"}, "done": {"final": true}},
  "transitions": [{"from": "todo", "to": "doing"}, {"from": "doing", "to": "done"}],
  "fields": {"type": {"type": "string"}},
  "tracker": {"push": {"levels": ["Epic","Story","Subtask"], "types": ["Bug"]}, "report": {"status": {"doing": "In Progress"}}}
}`
	path := filepath.Join(t.TempDir(), "pr.json")
	if err := os.WriteFile(path, []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}
	e.envVars["RIG_WORKFLOW"] = path
	e.fk = trackertest.New(caps, nil, []string{"In Progress"})
	e.fk.Types = pushTypes
	e.tr = e.fk
	epic := e.task("epic", "")
	story := e.task("story", epic)
	if code := e.run("tracker", "push", epic); code != 0 {
		t.Fatalf("push epic: %d %s", code, e.err.String())
	}
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	if code := e.run("task", "move", story, "doing"); code != 0 {
		t.Fatalf("move: %d %s", code, e.err.String())
	}
	if code := e.run("tracker", "report", story); code != 0 {
		t.Fatalf("report: %d %s", code, e.err.String())
	}
	if len(e.fk.StatusCalls) != 1 || len(e.fk.Comments) != 1 {
		t.Fatalf("setup: %d statuses, %d comments", len(e.fk.StatusCalls), len(e.fk.Comments))
	}
	links := e.externals(story)
	if got := statusOf(t, e.pushJSON(t, 0, story)); got != "attached" {
		t.Fatalf("status %q", got)
	}
	if e.externals(story) != links {
		t.Fatal("the resume wrote an external event")
	}
	if code := e.run("tracker", "report", story); code != 0 {
		t.Fatalf("second report: %d %s", code, e.err.String())
	}
	if len(e.fk.StatusCalls) != 1 || len(e.fk.Comments) != 1 {
		t.Fatalf("re-sent: %d statuses, %d comments", len(e.fk.StatusCalls), len(e.fk.Comments))
	}
}

// AC5: a link with Attach and no Parent whose issue is attached remotely
// (here by hand, after the failed attach) is verified without Create or
// AttachParent, then skipped with no Issue call.
func TestTrackerPushVerifiesUnrecordedAttach(t *testing.T) {
	e, epic, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	if err := e.fk.AttachParent(ctx, e.linkOf(story).Key, e.linkOf(epic).Key); err != nil {
		t.Fatal(err)
	}
	att, created := len(e.fk.Attached), len(e.fk.Created)
	if got := statusOf(t, e.pushJSON(t, 0, story)); got != "verified" || len(e.fk.Attached) != att || len(e.fk.Created) != created {
		t.Fatalf("status %q", got)
	}
	if e.linkOf(story).ParentKey != e.linkOf(epic).Key {
		t.Fatalf("link %+v", e.linkOf(story))
	}
	n := len(e.fk.IssueCalls)
	if out := e.pushJSON(t, 0, story); len(out.Skipped) != 1 || len(e.fk.IssueCalls) != n {
		t.Fatalf("%+v", out)
	}
}

// AC6: more links push does not own are skipped with no tracker call: an
// unkeyed intent from an older rig before a hand link, and a child created as
// a root then re-parented under a linked parent.
func TestTrackerPushSkipsUnownedLinks(t *testing.T) {
	t.Run("older rig intent only", func(t *testing.T) {
		e, epic, story := attachEnv(t)
		ex := e.linkOf(epic)
		intent, err := store.NewEvent(store.KindTrackerPush, store.TrackerPushData{
			Marker: e.marker("story"), Kind: ex.Kind, Host: ex.Host, Project: ex.Project,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.st().Update(ctx, story, func(store.Task, []store.Finding) ([]store.Event, error) {
			return []store.Event{intent}, nil
		}); err != nil {
			t.Fatal(err)
		}
		if code := e.run("task", "link", story, "github:"+e.handIssue(t, "")); code != 0 {
			t.Fatalf("link: %d %s", code, e.err.String())
		}
		n, att := len(e.fk.IssueCalls), len(e.fk.Attached)
		if out := e.pushJSON(t, 0, story); len(out.Skipped) != 1 || len(out.Pushed) != 0 || len(e.fk.IssueCalls) != n || len(e.fk.Attached) != att {
			t.Fatalf("%+v", out)
		}
	})
	t.Run("created as a root then re-parented", func(t *testing.T) {
		e, epic, _ := attachEnv(t)
		loose := e.task("loose", "")
		if code := e.run("tracker", "push", loose); code != 0 {
			t.Fatal(e.err.String())
		}
		if code := e.run("task", "parent", loose, epic); code != 0 {
			t.Fatal(e.err.String())
		}
		n, att := len(e.fk.IssueCalls), len(e.fk.Attached)
		if out := e.pushJSON(t, 0, loose); len(out.Skipped) != 1 || len(out.Pushed) != 0 || len(e.fk.IssueCalls) != n || len(e.fk.Attached) != att {
			t.Fatalf("%+v", out)
		}
	})
}

// AC17 (f-f5ga): a cleanly attached child moved to another linked parent is
// skipped, not reported as wrong-parent; a new sibling is still created.
func TestTrackerPushReparentedCleanChildIsSkipped(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	a := e.task("a", "")
	b := e.task("b", a)
	c := e.task("c", a)
	if code := e.run("tracker", "push", a, "--tree"); code != 0 {
		t.Fatalf("push: %d %s", code, e.err.String())
	}
	if code := e.run("task", "parent", c, b); code != 0 {
		t.Fatal(e.err.String())
	}
	e.task("sib", b)
	n, created := len(e.fk.IssueCalls), len(e.fk.Created)
	var out pushJSON
	if code := e.json(&out, "tracker", "push", b, "--tree"); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if len(e.fk.IssueCalls) != n || len(e.fk.Created) != created+1 || len(out.Pushed) != 1 || out.Pushed[0].Status != "created" {
		t.Fatalf("%+v, %d issue calls, %d creates", out, len(e.fk.IssueCalls)-n, len(e.fk.Created)-created)
	}
	skipped := false
	for _, it := range out.Skipped {
		skipped = skipped || it.Task == c
	}
	if !skipped {
		t.Fatalf("child not skipped: %+v", out)
	}
}

// AC18 (f-ymrh): unlinking and relinking a created-not-attached child to the
// same key leaves it skipped: the keyed record from before the relink is not
// honoured.
func TestTrackerPushRelinkToSameKeyIsSkipped(t *testing.T) {
	for _, tc := range []struct {
		name        string
		otherParent bool
	}{{"no parent", false}, {"under another parent", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, story := attachEnv(t)
			other := e.task("other", "")
			if code := e.run("tracker", "push", other); code != 0 {
				t.Fatal(e.err.String())
			}
			e.fk.CreateAttachFailN = 3
			if got := statusOf(t, e.pushJSON(t, 2, story)); got != "created-not-attached" {
				t.Fatalf("status %q", got)
			}
			key := e.linkOf(story).Key
			if tc.otherParent {
				if err := e.fk.AttachParent(ctx, key, e.linkOf(other).Key); err != nil {
					t.Fatal(err)
				}
			}
			if code := e.run("task", "unlink", story); code != 0 {
				t.Fatalf("unlink: %d %s", code, e.err.String())
			}
			if code := e.run("task", "link", story, "github:"+key); code != 0 {
				t.Fatalf("link: %d %s", code, e.err.String())
			}
			n, att := len(e.fk.IssueCalls), len(e.fk.Attached)
			out := e.pushJSON(t, 0, story)
			if len(out.Skipped) != 1 || len(out.Pushed) != 0 || len(e.fk.IssueCalls) != n || len(e.fk.Attached) != att {
				t.Fatalf("%+v, %d issue calls", out, len(e.fk.IssueCalls)-n)
			}
		})
	}
}

// AC19: ownership follows the update stamp, never the position in a merged
// log. Two clones share a log to seq N; one pushes (link N+1, record N+2),
// the other writes its own event.
func TestTrackerPushOwnershipSurvivesMerge(t *testing.T) {
	l := trackerLink{Kind: "github", Project: "acme/rig"}
	at := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	mk := func(id string, seq int, when time.Time, kind string, data any) store.Event {
		ev, err := store.NewEvent(kind, data)
		if err != nil {
			t.Fatal(err)
		}
		ev.V, ev.ID, ev.Seq, ev.Time = store.Version, id, seq, when
		return ev
	}
	ext := store.ExternalData{Kind: "github", Project: "acme/rig", Key: "NEW-3"}
	pending := store.TrackerPushData{Marker: "m", Kind: "github", Project: "acme/rig", Key: "NEW-3", Attach: "NEW-1"}
	base := []store.Event{mk("01", 1, at.Add(-time.Hour), store.KindTrackerPush, store.TrackerPushData{Marker: "m", Kind: "github", Project: "acme/rig"})}
	clone := func(evs ...store.Event) []store.Event { return append(append([]store.Event{}, base...), evs...) }

	// Clone B's event takes seq 2 with a later ULID, between A's link and record.
	a := clone(mk("02", 2, at, store.KindExternal, ext), mk("03", 3, at, store.KindTrackerPush, pending))
	b := clone(mk("09", 2, at.Add(time.Minute), store.KindTrackerPush, store.TrackerPushData{Marker: "x", Kind: "github", Project: "acme/rig"}))
	merged := store.Merge(a, b)
	if merged[2].ID != "09" {
		t.Fatalf("setup: other clone's event is not between link and record: %+v", merged)
	}
	if m, ok := pendingAttach(merged, l, "NEW-3"); !ok || m != "m" {
		t.Fatalf("A's link not owned after merge: %q %v", m, ok)
	}

	// B instead unlinks (seq 2) and hand-relinks the same key (seq 3).
	b2 := clone(mk("08", 2, at.Add(time.Minute), store.KindExternal, store.ExternalData{}), mk("0a", 3, at.Add(time.Minute), store.KindExternal, ext))
	merged = store.Merge(a, b2)
	if _, ok := pendingAttach(merged, l, "NEW-3"); ok {
		t.Fatalf("B's hand link is owned after merge: %+v", merged)
	}

	// B hand-links the same key at seq 2 a minute later; A's record keeps seq 3,
	// right after the latest link but stamped with another Time.
	b3 := clone(mk("0b", 2, at.Add(time.Minute), store.KindExternal, ext))
	merged = store.Merge(a, b3)
	if _, ok := pendingAttach(merged, l, "NEW-3"); ok {
		t.Fatalf("record at link Seq+1 with another Time is owned: %+v", merged)
	}
}

// AC20 (f-tatz): a child found by marker search records a pending attach, so
// the next push attaches it (or verifies it) instead of skipping it.
func TestTrackerPushMarkerFoundChildResumesAttach(t *testing.T) {
	for _, tc := range []struct {
		name    string
		already bool
	}{{"unattached", false}, {"already under the parent", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e, epic, story := attachEnv(t)
			pk := e.linkOf(epic).Key
			e.fk.FailCreateN = 2
			if code := e.run("tracker", "push", story); code != 2 || e.intents(story) != 1 {
				t.Fatalf("exit %d, intents %d", code, e.intents(story))
			}
			e.fk.FailCreateN = 0
			ni := tracker.NewIssue{Type: "Story", Title: "story", Labels: []string{e.marker("story")}}
			if tc.already {
				ni.ParentKey = pk
			}
			made, err := e.fk.Create(ctx, ni)
			if err != nil {
				t.Fatal(err)
			}
			creates, attached := len(e.fk.Created), len(e.fk.Attached)
			if got := statusOf(t, e.pushJSON(t, 0, story)); got != "linked" {
				t.Fatalf("status %q", got)
			}
			if recs := e.keyedRecs(story); len(recs) != 1 || recs[0].Key != made.Key || recs[0].Attach != pk || recs[0].Parent != "" {
				t.Fatalf("keyed records %+v", recs)
			}
			got := statusOf(t, e.pushJSON(t, 0, story))
			recs := e.keyedRecs(story)
			if len(e.fk.Created) != creates || len(recs) != 2 || recs[1].Parent != pk || e.linkOf(story).ParentKey != pk {
				t.Fatalf("status %q, creates %d, records %+v, link %+v", got, len(e.fk.Created)-creates, recs, e.linkOf(story))
			}
			if tc.already && (got != "verified" || len(e.fk.Attached) != attached) {
				t.Fatalf("status %q, %d attaches", got, len(e.fk.Attached)-attached)
			}
			if !tc.already && (got != "attached" || len(e.fk.Attached) != attached+1) {
				t.Fatalf("status %q, %d attaches", got, len(e.fk.Attached)-attached)
			}
		})
	}
}

// creatingTracker snapshots stderr at each Create call.
type creatingTracker struct {
	tracker.Tracker
	onCreate func()
}

func (c creatingTracker) Create(ctx context.Context, ni tracker.NewIssue) (tracker.Issue, error) {
	c.onCreate()
	return c.Tracker.Create(ctx, ni)
}

// AC4: the possible-duplicate warning reaches stderr before the Create that
// follows it runs, not after Push returns.
func TestTrackerPushWarnsBeforeCreate(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	epic := e.task("epic", "")
	e.fk.FailCreateN = 1
	if code := e.run("tracker", "push", epic); code != 2 {
		t.Fatalf("exit %d", code)
	}
	e.fk.FailCreateN = 0
	e.err.Reset()
	base := e.a.now()
	e.a.now = func() time.Time { return base.Add(pushSettle + time.Minute) }
	var seen string
	e.tr = creatingTracker{Tracker: e.fk, onCreate: func() { seen = e.err.String() }}
	if code := e.run("tracker", "push", epic); code != 0 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if !strings.Contains(seen, "duplicate is possible") {
		t.Fatalf("stderr at Create: %q", seen)
	}
}

// AC1 (f-14bw): a task unlinked and hand-linked to the same key while the
// resume's tracker call runs gets no event from the resume.
func TestTrackerPushResumeRelinkedMidCallWritesNothing(t *testing.T) {
	e, _, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	key := e.linkOf(story).Key
	done := false
	e.fk.OnIssue = func(string) {
		if done {
			return
		}
		done = true
		if code := e.run("task", "unlink", story); code != 0 {
			t.Errorf("unlink: %d %s", code, e.err.String())
		}
		if code := e.run("task", "link", story, "github:"+key); code != 0 {
			t.Errorf("link: %d %s", code, e.err.String())
		}
		e.out.Reset() // the hook's own output is not the push's
	}
	tk, _ := e.st().Task(ctx, story)
	before, _ := e.st().Events(ctx, tk.ID)
	e.err.Reset()
	var out pushJSON
	if code := e.json(&out, "tracker", "push", story); code != 2 {
		t.Fatalf("exit %d: %s", code, e.err.String())
	}
	if len(out.Pushed) != 1 || !strings.Contains(out.Pushed[0].Error, "the task's link changed during the push") {
		t.Fatalf("%+v", out)
	}
	after, _ := e.st().Events(ctx, tk.ID)
	// The hook's unlink and link are the only new events: none is a push record.
	for _, ev := range after[len(before):] {
		if ev.Kind == store.KindTrackerPush {
			t.Fatalf("the resume wrote %s", ev.Kind)
		}
	}
	if x := e.linkOf(story); x == nil || x.ParentKey != "" {
		t.Fatalf("link %+v", x)
	}
}

// resumeRefresh fails an attach, applies change, resumes, then refreshes and
// returns the story's refresh row.
func resumeRefresh(t *testing.T, change func(e *pushEnv, story string)) refreshRow {
	t.Helper()
	e, _, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	change(e, story)
	if got := statusOf(t, e.pushJSON(t, 0, story)); got != "attached" {
		t.Fatalf("status %q", got)
	}
	var out refreshed
	if code := e.json(&out, "tracker", "refresh", story); code != 0 {
		t.Fatalf("refresh: %d %s", code, e.err.String())
	}
	if len(out.Tasks) != 1 {
		t.Fatalf("%+v", out)
	}
	return out.Tasks[0]
}

// AC3 (f-y5p5): a title changed on the tracker before the resume is taken by
// the next refresh without a replaced entry.
func TestTrackerPushResumeThenRefreshNoFalseReplaced(t *testing.T) {
	r := resumeRefresh(t, func(e *pushEnv, story string) {
		if err := e.fk.SetTitle(e.linkOf(story).Key, "Tracker title"); err != nil {
			t.Fatal(err)
		}
	})
	if r.Status != "updated" || len(r.Replaced) != 0 || strings.Join(r.Changed, ",") != "title" {
		t.Fatalf("%+v", r)
	}
}

// AC4: a local title edit before the resume is still reported as replaced.
func TestTrackerPushResumeThenRefreshReportsLocalEdit(t *testing.T) {
	r := resumeRefresh(t, func(e *pushEnv, story string) {
		if err := e.fk.SetTitle(e.linkOf(story).Key, "Tracker title"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st().Update(ctx, story, func(store.Task, []store.Finding) ([]store.Event, error) {
			ev, err := store.NewEvent(store.KindField, store.FieldData{Name: "title", Value: "my edit"})
			return []store.Event{ev}, err
		}); err != nil {
			t.Fatal(err)
		}
	})
	if len(r.Replaced) != 1 || r.Replaced[0].Field != "title" || r.Replaced[0].Lost != "my edit" {
		t.Fatalf("%+v", r)
	}
}

// AC6 (f-agfe): a child under a parent in another repository is wrong-parent,
// with no attach.
func TestTrackerPushResumeForeignParentIsWrongParent(t *testing.T) {
	e, _, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	if err := e.fk.SetForeign(e.linkOf(story).Key, "acme/other#12"); err != nil {
		t.Fatal(err)
	}
	n := len(e.fk.Attached)
	out := e.pushJSON(t, 2, story)
	if got := statusOf(t, out); got != "wrong-parent" || len(e.fk.Attached) != n || !strings.Contains(out.Pushed[0].Error, "acme/other#12") {
		t.Fatalf("%+v", out)
	}
}

// taskEvents returns the story's log.
func (e *pushEnv) taskEvents(story string) []store.Event {
	e.t.Helper()
	tk, err := e.st().Task(ctx, story)
	if err != nil {
		e.t.Fatal(err)
	}
	evs, err := e.st().Events(ctx, tk.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return evs
}

func countEvKind(evs []store.Event, kind string) int {
	n := 0
	for _, ev := range evs {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

// AC9: a resume on a link created with a snapshot writes no TrackerSync.
func TestTrackerPushResumeWritesNoSnapshotOnSnapshotLink(t *testing.T) {
	e, _, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	before := countEvKind(e.taskEvents(story), store.KindTrackerSync)
	if before == 0 {
		t.Fatal("the create wrote no snapshot")
	}
	e.pushJSON(t, 0, story)
	if got := countEvKind(e.taskEvents(story), store.KindTrackerSync); got != before {
		t.Fatalf("tracker-sync events %d, want %d", got, before)
	}
}

// AC10 (f-dmg0): on a link with no snapshot, a local edit survives the resume
// as a reported loss on the next refresh.
func TestTrackerPushResumeNoSnapshotLinkReportsLocalEdit(t *testing.T) {
	e, _, story := attachEnv(t)
	e.fk.FailCreateReadN = 2
	if got := statusOf(t, e.pushJSON(t, 2, story)); got != "created-with-error" {
		t.Fatalf("status %q", got)
	}
	if x := e.linkOf(story); x.Rev != "" || x.Snapshot != nil {
		t.Fatalf("link %+v", x)
	}
	if _, err := e.st().Update(ctx, story, func(store.Task, []store.Finding) ([]store.Event, error) {
		ev, err := store.NewEvent(store.KindField, store.FieldData{Name: "title", Value: "my edit"})
		return []store.Event{ev}, err
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.fk.SetTitle(e.linkOf(story).Key, "Tracker title"); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, e.pushJSON(t, 0, story)); got != "verified" {
		t.Fatalf("status %q", got)
	}
	var out refreshed
	if code := e.json(&out, "tracker", "refresh", story); code != 0 || len(out.Tasks) != 1 {
		t.Fatalf("refresh: %d %s %+v", code, e.err.String(), out)
	}
	if r := out.Tasks[0]; len(r.Replaced) != 1 || r.Replaced[0].Field != "title" || r.Replaced[0].Lost != "my edit" {
		t.Fatalf("%+v", r)
	}
}

// AC1b, AC11: a refresh that writes a snapshot and a field event while the
// resume's tracker call runs neither stops the resume nor gets a second
// snapshot from it.
func TestTrackerPushResumeSurvivesConcurrentRefresh(t *testing.T) {
	e, epic, story := attachEnv(t)
	e.fk.FailCreateReadN = 2
	e.pushJSON(t, 2, story)
	if err := e.fk.SetTitle(e.linkOf(story).Key, "Tracker title"); err != nil {
		t.Fatal(err)
	}
	done := false
	e.fk.OnIssue = func(string) {
		if done {
			return
		}
		done = true
		if code := e.run("tracker", "refresh", story); code != 0 {
			t.Errorf("refresh: %d %s", code, e.err.String())
		}
		e.out.Reset()
	}
	before := countEvKind(e.taskEvents(story), store.KindTrackerSync)
	e.err.Reset()
	if got := statusOf(t, e.pushJSON(t, 0, story)); got != "verified" && got != "attached" {
		t.Fatalf("status %q", got)
	}
	evs := e.taskEvents(story)
	if before != 0 || countEvKind(evs, store.KindTrackerSync) != 1 {
		t.Fatalf("tracker-sync events %d before, %d after; want 0, 1", before, countEvKind(evs, store.KindTrackerSync))
	}
	if x := e.linkOf(story); x.ParentKey != e.linkOf(epic).Key {
		t.Fatalf("link %+v", x)
	}
}

// AC1b: a refresh that writes a snapshot and a field event during AttachParent
// does not stop the resume.
func TestTrackerPushResumeSurvivesRefreshDuringAttach(t *testing.T) {
	e, epic, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	if err := e.fk.SetTitle(e.linkOf(story).Key, "Tracker title"); err != nil {
		t.Fatal(err)
	}
	seen := 0
	e.fk.OnIssue = func(string) {
		seen++
		if seen != 2 { // the read after the attach
			return
		}
		if code := e.run("tracker", "refresh", story); code != 0 {
			t.Errorf("refresh: %d %s", code, e.err.String())
		}
		e.out.Reset()
	}
	e.err.Reset()
	if got := statusOf(t, e.pushJSON(t, 0, story)); got != "attached" {
		t.Fatalf("status %q", got)
	}
	if x := e.linkOf(story); x.ParentKey != e.linkOf(epic).Key {
		t.Fatalf("link %+v", x)
	}
}

// mappedWorkflow maps a field for every attribute beyond title and body.
func mappedWorkflow(t *testing.T) string {
	t.Helper()
	wf := `{
  "name": "pw", "version": 1, "initial": "todo",
  "states": {"todo": {"action": "start"}, "done": {"final": true}},
  "transitions": [{"from": "todo", "to": "done"}],
  "fields": {"ac": {"type": "list"}, "tags": {"type": "list"}, "prio": {"type": "string"},
    "who": {"type": "string"}, "type": {"type": "string"}},
  "tracker": {"push": {"levels": ["Epic", "Story"], "types": ["Bug"]},
    "map": {"title": "title", "body": "description", "ac": "acceptance", "tags": "labels",
      "prio": "priority", "who": "assignee", "type": "type"}}
}`
	path := filepath.Join(t.TempDir(), "mapped.json")
	if err := os.WriteFile(path, []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func mappedEnv(t *testing.T) *pushEnv {
	t.Helper()
	e := newPushEnv(t, pushCaps)
	e.envVars["RIG_WORKFLOW"] = mappedWorkflow(t)
	return e
}

var unsentFields = []string{`ac=["one","two"]`, "prio=high", `tags=["x","y"]`}

// assigns is the fake tracker once a person has set the assignee on issues.
type assigns struct {
	*trackertest.Tracker
	who string
}

func (a assigns) Issue(ctx context.Context, key string) (tracker.Issue, error) {
	is, err := a.Tracker.Issue(ctx, key)
	is.Assignee, is.Rev = a.who, is.Rev+"+assigned"
	return is, err
}

func (e *pushEnv) refreshRowOf(t *testing.T, short string) refreshRow {
	t.Helper()
	var out refreshed
	e.err.Reset()
	if code := e.json(&out, "tracker", "refresh", short); code != 0 || len(out.Tasks) != 1 {
		t.Fatalf("refresh: %d %s %+v", code, e.err.String(), out)
	}
	return out.Tasks[0]
}

func (e *pushEnv) fieldsOf(short string) map[string]any {
	e.t.Helper()
	tk, err := e.st().Task(ctx, short)
	if err != nil {
		e.t.Fatal(err)
	}
	return tk.Fields
}

func wantUnsentKept(t *testing.T, f map[string]any) {
	t.Helper()
	got, _ := json.Marshal([]any{f["ac"], f["prio"], f["tags"]})
	if string(got) != `[["one","two"],"high",["x","y"]]` {
		t.Fatalf("ac, prio, tags = %s", got)
	}
}

// AC1, AC2, AC3, AC6: fields push did not send survive a refresh and stay
// the task's; fields the task had empty are the tracker's.
func TestTrackerPushAuditD1KeepsUnsentFields(t *testing.T) {
	e := mappedEnv(t)
	epic := e.task("epic", "", unsentFields...)
	e.pushJSON(t, 0, epic)
	if r := e.refreshRowOf(t, epic); r.Status != "unchanged" {
		t.Fatalf("%+v", r)
	}
	wantUnsentKept(t, e.fieldsOf(epic))
	if got := strings.Join(e.linkOf(epic).Owned, ","); got != "body,title,type,who" {
		t.Fatalf("owned %s", got)
	}
	if code := e.run("task", "set", epic, "--field", "prio=low"); code != 0 {
		t.Fatalf("set prio: %d %s", code, e.err.String())
	}
	if code := e.run("task", "set", epic, "--field", "title=other"); code != 1 {
		t.Fatalf("set title: %d %s", code, e.err.String())
	}
	e.tr = assigns{e.fk, "sam"}
	if r := e.refreshRowOf(t, epic); strings.Join(r.Changed, ",") != "who" || e.fieldsOf(epic)["who"] != "sam" {
		t.Fatalf("%+v %v", r, e.fieldsOf(epic))
	}
}

// noTypes is a tracker that lists no issue types, so push sends none.
type noTypes struct{ *trackertest.Tracker }

func (noTypes) IssueTypes(context.Context) ([]tracker.IssueType, error) {
	return nil, tracker.ErrUnsupported
}

// AC4: a sent type and sent acceptance are owned; an unsent type is not.
func TestTrackerPushAuditD1OwnsSentFields(t *testing.T) {
	e := mappedEnv(t)
	short := e.task("bug", "", "type=Bug")
	e.pushJSON(t, 0, short)
	if got := strings.Join(e.linkOf(short).Owned, ","); got != "ac,body,prio,tags,title,type,who" {
		t.Fatalf("owned %s", got)
	}

	e = mappedEnv(t)
	e.tr = noTypes{e.fk}
	short = e.task("bug", "", "type=Bug")
	e.pushJSON(t, 0, short)
	if r := e.refreshRowOf(t, short); r.Status != "unchanged" || e.fieldsOf(short)["type"] != "Bug" {
		t.Fatalf("%+v %v", r, e.fieldsOf(short))
	}

	e = &pushEnv{trkEnv: newTrkEnv(t, map[string]any{"kind": "jira", "url": "https://acme.example.com", "project": "RIG",
		"jira": map[string]any{"acceptanceField": "customfield_10020"}})}
	_ = e.stores[storeKeychain].Set(ctx, "jira:acme.example.com", secret.Secret{User: "me@example.com", Token: "t"})
	e.envVars["RIG_WORKFLOW"] = mappedWorkflow(t)
	e.fk = trackertest.New(pushCaps, nil, nil)
	e.fk.Types = pushTypes
	e.tr = e.fk
	short = e.task("epic", "", "ac=one,two")
	e.pushJSON(t, 0, short)
	if !slices.Contains(e.linkOf(short).Owned, "ac") {
		t.Fatalf("owned %v", e.linkOf(short).Owned)
	}
}

// AC5: the snapshot of a create, a marker-found link and a resume holds the
// link's owned fields, and the refresh after it writes nothing.
func TestTrackerPushAuditD1SnapshotMatchesOwned(t *testing.T) {
	quiet := func(t *testing.T, e *pushEnv, short string) {
		t.Helper()
		x := e.linkOf(short)
		var snap []string
		for name := range x.Snapshot {
			snap = append(snap, name)
		}
		slices.Sort(snap)
		if !slices.Equal(snap, x.Owned) || slices.Contains(x.Owned, "prio") {
			t.Fatalf("snapshot %v, owned %v", snap, x.Owned)
		}
		n := len(e.taskEvents(short))
		e.refreshRowOf(t, short)
		if evs := e.taskEvents(short); len(evs) != n {
			t.Fatalf("refresh wrote %v", evs[n:])
		}
		wantUnsentKept(t, e.fieldsOf(short))
	}
	t.Run("create", func(t *testing.T) {
		e := mappedEnv(t)
		short := e.task("epic", "", unsentFields...)
		e.pushJSON(t, 0, short)
		quiet(t, e, short)
	})
	t.Run("found", func(t *testing.T) {
		e := mappedEnv(t)
		short := e.task("epic", "", unsentFields...)
		e.fk.FailCreateN = 1
		e.pushJSON(t, 2, short)
		made := issue("77", "Title epic")
		made.Description, made.Type, made.Rev = "Body epic", "Epic", "r1"
		made.Labels = []string{e.marker("epic")}
		e.fk = trackertest.New(pushCaps, []tracker.Issue{made}, nil)
		e.fk.Types = pushTypes
		e.tr = e.fk
		if got := statusOf(t, e.pushJSON(t, 0, short)); got != "linked" {
			t.Fatalf("status %q", got)
		}
		quiet(t, e, short)
	})
	t.Run("resume", func(t *testing.T) {
		e := mappedEnv(t)
		epic := e.task("epic", "")
		short := e.task("story", epic, unsentFields...)
		e.pushJSON(t, 0, epic)
		e.fk.FailCreateReadN = 2
		e.pushJSON(t, 2, short)
		e.pushJSON(t, 0, short)
		quiet(t, e, short)
	})
}

// jiraMappedEnv is mappedEnv on a jira that takes acceptance.
func jiraMappedEnv(t *testing.T) *pushEnv {
	t.Helper()
	e := &pushEnv{trkEnv: newTrkEnv(t, map[string]any{"kind": "jira", "url": "https://acme.example.com", "project": "RIG",
		"jira": map[string]any{"acceptanceField": "customfield_10020"}})}
	_ = e.stores[storeKeychain].Set(ctx, "jira:acme.example.com", secret.Secret{User: "me@example.com", Token: "t"})
	e.envVars["RIG_WORKFLOW"] = mappedWorkflow(t)
	e.fk = trackertest.New(pushCaps, nil, nil)
	e.fk.Types = pushTypes
	e.tr = e.fk
	return e
}

// foundAfterFailure fails a push after its intent, sets field on the task,
// then retries against a tracker holding the issue the first push made.
func (e *pushEnv) foundAfterFailure(t *testing.T, key, field string, holds func(*tracker.Issue)) string {
	t.Helper()
	short := e.task("epic", "")
	e.fk.FailCreateN = 1
	e.pushJSON(t, 2, short)
	if code := e.run("task", "set", short, "--field", field); code != 0 {
		t.Fatalf("set: %d %s", code, e.err.String())
	}
	made := issue(key, "Title epic")
	made.Description, made.Type = "Body epic", "Epic"
	made.Labels = []string{e.marker("epic")}
	holds(&made)
	e.fk = trackertest.New(pushCaps, []tracker.Issue{made}, nil)
	e.fk.Types = pushTypes
	e.tr = e.fk
	if got := statusOf(t, e.pushJSON(t, 0, short)); got != "linked" {
		t.Fatalf("status %q", got)
	}
	return short
}

// AC4: on the found-by-marker path, sent is what the found issue holds.
func TestTrackerPushAuditD1FoundOwnsWhatTheIssueHolds(t *testing.T) {
	check := func(t *testing.T, e *pushEnv, short, name string, owned bool, want string) {
		t.Helper()
		if got := e.linkOf(short).Owned; slices.Contains(got, name) != owned {
			t.Fatalf("owned %v", got)
		}
		e.refreshRowOf(t, short)
		if got, _ := json.Marshal(e.fieldsOf(short)[name]); string(got) != want {
			t.Fatalf("%s = %s", name, got)
		}
	}
	t.Run("acceptance the issue lacks", func(t *testing.T) {
		e := jiraMappedEnv(t)
		short := e.foundAfterFailure(t, "RIG-7", "ac=one", func(*tracker.Issue) {})
		check(t, e, short, "ac", false, `["one"]`)
	})
	t.Run("acceptance the issue holds", func(t *testing.T) {
		e := jiraMappedEnv(t)
		short := e.foundAfterFailure(t, "RIG-7", "ac=one", func(is *tracker.Issue) { is.Acceptance = []string{"one"} })
		check(t, e, short, "ac", true, `["one"]`)
	})
	t.Run("type the issue does not have", func(t *testing.T) {
		e := mappedEnv(t)
		short := e.foundAfterFailure(t, "77", "type=Bug", func(*tracker.Issue) {})
		check(t, e, short, "type", false, `"Bug"`)
	})
	t.Run("other attribute in another case", func(t *testing.T) {
		e := mappedEnv(t)
		short := e.foundAfterFailure(t, "77", "prio=high", func(is *tracker.Issue) { is.Priority = "High" })
		check(t, e, short, "prio", false, `"high"`)
	})
}

// AC2, AC6: title and body stay owned on a found issue that holds the old value.
func TestTrackerPushAuditD1FoundOwnsTitleAndBody(t *testing.T) {
	for _, name := range []string{"title", "body"} {
		t.Run(name, func(t *testing.T) {
			e := mappedEnv(t)
			short := e.foundAfterFailure(t, "77", name+"=Edited", func(*tracker.Issue) {})
			if got := e.linkOf(short).Owned; !slices.Contains(got, name) {
				t.Fatalf("owned %v", got)
			}
		})
	}
}

// AC2: a mapped field holding an empty string or list counts as empty.
func TestTrackerPushAuditD1OwnsBlankFields(t *testing.T) {
	e := mappedEnv(t)
	short := e.task("epic", "", "ac=", "prio=", "tags=")
	e.pushJSON(t, 0, short)
	if got := strings.Join(e.linkOf(short).Owned, ","); got != "ac,body,prio,tags,title,type,who" {
		t.Fatalf("owned %s", got)
	}
}

// reworded is a tracker that answers a create with acceptance in its own form.
type reworded struct{ *trackertest.Tracker }

func (r reworded) Create(ctx context.Context, ni tracker.NewIssue) (tracker.Issue, error) {
	is, err := r.Tracker.Create(ctx, ni)
	is.Acceptance = []string{"reworded"}
	return is, err
}

// AC5: push leaves a task's acceptance alone when the tracker rewords it.
func TestTrackerPushAuditD1KeepsSentAcceptance(t *testing.T) {
	e := jiraMappedEnv(t)
	e.tr = reworded{e.fk}
	short := e.task("epic", "", "ac=one")
	e.pushJSON(t, 0, short)
	if got, _ := json.Marshal(e.fieldsOf(short)["ac"]); string(got) != `["one"]` {
		t.Fatalf("ac = %s", got)
	}
}

// AC7: with no map, linking a found issue writes no field event for an empty body.
func TestTrackerPushAuditD1UnmappedWritesNoBody(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	short := e.task("epic", "")
	if code := e.run("task", "set", short, "--field", "body="); code != 0 {
		t.Fatalf("set: %d %s", code, e.err.String())
	}
	e.fk.FailCreateN = 1
	e.pushJSON(t, 2, short)
	made := issue("77", "Title epic")
	made.Description, made.Rev = "from the tracker", "r1"
	made.Labels = []string{e.marker("epic")}
	e.fk = trackertest.New(pushCaps, []tracker.Issue{made}, nil)
	e.fk.Types = pushTypes
	e.tr = e.fk
	n := len(e.taskEvents(short))
	e.pushJSON(t, 0, short)
	for _, ev := range e.taskEvents(short)[n:] {
		if ev.Kind == store.KindField {
			t.Fatalf("field event %s", ev.Data)
		}
	}
}

// AC9: a type in neither list is refused, with or without a tracker section.
func TestTrackerPushAuditD1RefusesUnlistedType(t *testing.T) {
	for _, levels := range []string{`["Epic"]`, ""} {
		e := newPushEnv(t, pushCaps)
		e.envVars["RIG_WORKFLOW"] = pushWorkflow(t, levels)
		short := e.task("epic", "", "type=Story")
		e.err.Reset()
		if code := e.run("tracker", "push", short); code != 1 || len(e.fk.Created) != 0 ||
			!strings.Contains(e.err.String(), `type "Story" is not in tracker.push.types`) {
			t.Fatalf("levels %q: exit %d, creates %d: %s", levels, code, len(e.fk.Created), e.err.String())
		}
	}
}

// duringCreate runs do while the create is in flight.
type duringCreate struct {
	*trackertest.Tracker
	do func()
}

func (d duringCreate) Create(ctx context.Context, ni tracker.NewIssue) (tracker.Issue, error) {
	d.do()
	return d.Tracker.Create(ctx, ni)
}

// AC1, AC4: owned is computed from the task as it is when the link is
// recorded, and a type is sent only if the task still holds it.
func TestTrackerPushAuditD1SetDuringCreate(t *testing.T) {
	for _, c := range []struct{ name, field, value string }{
		{"unsent field", "prio", "high"},
		{"type changed", "type", "Bug"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := mappedEnv(t)
			short := e.task("epic", "")
			e.tr = duringCreate{e.fk, func() {
				if code := e.run("task", "set", short, "--field", c.field+"="+c.value); code != 0 {
					t.Errorf("set: %d %s", code, e.err.String())
				}
				e.out.Reset() // the hook's own output is not the push's
			}}
			e.pushJSON(t, 0, short)
			if got := e.linkOf(short).Owned; slices.Contains(got, c.field) {
				t.Fatalf("owned %v", got)
			}
			e.refreshRowOf(t, short)
			if got := e.fieldsOf(short)[c.field]; got != c.value {
				t.Fatalf("%s = %v", c.field, got)
			}
		})
	}
}

// lowerTypes returns issue types in lower case, as GitLab does.
type lowerTypes struct{ *trackertest.Tracker }

func (l lowerTypes) Create(ctx context.Context, ni tracker.NewIssue) (tracker.Issue, error) {
	is, err := l.Tracker.Create(ctx, ni)
	is.Type = strings.ToLower(is.Type)
	return is, err
}

func (l lowerTypes) Issue(ctx context.Context, key string) (tracker.Issue, error) {
	is, err := l.Tracker.Issue(ctx, key)
	is.Type = strings.ToLower(is.Type)
	return is, err
}

func (l lowerTypes) Search(ctx context.Context, q tracker.Query) ([]tracker.IssueRef, error) {
	refs, err := l.Tracker.Search(ctx, q)
	for i := range refs {
		refs[i].Type = strings.ToLower(refs[i].Type)
	}
	return refs, err
}

// AC9: a type push wrote from tracker.push.levels is accepted again, in any
// letter case, and sent in the workflow's spelling.
func TestTrackerPushAuditD1RepushesLevelType(t *testing.T) {
	for _, c := range []struct {
		name, written string
		lower         bool
	}{{"as sent", "Epic", false}, {"lower case", "epic", true}} {
		t.Run(c.name, func(t *testing.T) {
			e := mappedEnv(t)
			if c.lower {
				e.tr = lowerTypes{e.fk}
			}
			short := e.task("epic", "")
			e.pushJSON(t, 0, short)
			if got := e.fieldsOf(short)["type"]; got != c.written {
				t.Fatalf("type %v", got)
			}
			if code := e.run("task", "unlink", short); code != 0 {
				t.Fatalf("unlink: %d %s", code, e.err.String())
			}
			var dry pushJSON
			if code := e.json(&dry, "tracker", "push", short, "--dry-run"); code != 0 || len(dry.Pushed) != 1 || dry.Pushed[0].Payload["type"] != "Epic" {
				t.Fatalf("dry run: %d %s %+v", code, e.err.String(), dry)
			}
			e.pushJSON(t, 0, short)
			if !slices.Contains(e.linkOf(short).Owned, "type") {
				t.Fatalf("owned %v", e.linkOf(short).Owned)
			}
		})
	}
}

// quietRefresh fails unless a refresh reports unchanged and writes no event.
func (e *pushEnv) quietRefresh(t *testing.T, short string) {
	t.Helper()
	n := len(e.taskEvents(short))
	if r := e.refreshRowOf(t, short); r.Status != "unchanged" || len(e.taskEvents(short)) != n {
		t.Fatalf("refresh wrote: %+v", r)
	}
}

func (e *pushEnv) wantOwnedType(t *testing.T, short, want string) {
	t.Helper()
	if got := e.linkOf(short).Owned; !slices.Contains(got, "type") {
		t.Fatalf("owned %v", got)
	}
	if got := e.fieldsOf(short)["type"]; got != want {
		t.Fatalf("type %v", got)
	}
}

// AC9: an untyped child is levelled from a parent type in any letter case,
// whether the parent is pushed in the same run or already linked.
func TestTrackerPushAuditD1LevelsChildOfRespelledParent(t *testing.T) {
	e := mappedEnv(t)
	e.tr = lowerTypes{e.fk}
	epic := e.task("epic", "")
	e.pushJSON(t, 0, epic)
	e.task("story", epic)
	if code := e.run("tracker", "push", epic, "--tree"); code != 0 || len(e.fk.Created) != 2 || e.fk.Created[1].Type != "Story" {
		t.Fatalf("linked parent: %d %s %+v", code, e.err.String(), e.fk.Created)
	}

	e = mappedEnv(t)
	e.tr = lowerTypes{e.fk}
	epic = e.task("epic", "", "type=epic")
	e.task("story", epic)
	if code := e.run("tracker", "push", epic, "--tree"); code != 0 || len(e.fk.Created) != 2 || e.fk.Created[1].Type != "Story" {
		t.Fatalf("own type: %d %s %+v", code, e.err.String(), e.fk.Created)
	}
}

// AC9: a child is not created at or above its parent's level, however the
// tracker spells the parent's type.
func TestTrackerPushAuditD1RefusesChildAtRespelledParentLevel(t *testing.T) {
	e := mappedEnv(t)
	e.tr = lowerTypes{e.fk}
	epic := e.task("epic", "")
	e.pushJSON(t, 0, epic)
	child := e.task("story", epic, "type=Epic")
	e.err.Reset()
	if code := e.run("tracker", "push", child); code != 1 || len(e.fk.Created) != 1 ||
		!strings.Contains(e.err.String(), "is not below its parent's type") {
		t.Fatalf("exit %d, creates %d: %s", code, len(e.fk.Created), e.err.String())
	}
}

// AC4, AC5: a type set by hand and sent in the workflow's spelling is owned,
// and the task takes the spelling the tracker answers with.
func TestTrackerPushAuditD1OwnsTypeSentInWorkflowSpelling(t *testing.T) {
	e := mappedEnv(t)
	short := e.task("epic", "", "type=epic")
	e.pushJSON(t, 0, short)
	e.wantOwnedType(t, short, "Epic")
	e.quietRefresh(t, short)
}

// AC4, AC5: the same when the tracker answers in lower case, on a create and
// on an issue found by its marker.
func TestTrackerPushAuditD1TakesTrackerTypeSpelling(t *testing.T) {
	t.Run("created", func(t *testing.T) {
		e := mappedEnv(t)
		e.tr = lowerTypes{e.fk}
		short := e.task("bug", "", "type=Bug")
		e.pushJSON(t, 0, short)
		e.wantOwnedType(t, short, "bug")
		e.quietRefresh(t, short)
	})
	t.Run("found", func(t *testing.T) {
		e := mappedEnv(t)
		short := e.foundAfterFailure(t, "77", "type=Epic", func(is *tracker.Issue) { is.Type = "epic" })
		e.wantOwnedType(t, short, "epic")
		e.quietRefresh(t, short)
	})
	t.Run("found but unreadable", func(t *testing.T) {
		e := mappedEnv(t)
		short := e.task("epic", "")
		e.fk.FailCreateN = 1
		e.pushJSON(t, 2, short)
		if code := e.run("task", "set", short, "--field", "type=Epic"); code != 0 {
			t.Fatalf("set: %d %s", code, e.err.String())
		}
		made := issue("77", "Title epic")
		made.Type, made.Labels = "epic", []string{e.marker("epic")}
		e.tr = unreadable{trackertest.New(pushCaps, []tracker.Issue{made}, nil)}
		if got := statusOf(t, e.pushJSON(t, 0, short)); got != "linked" {
			t.Fatalf("status %q", got)
		}
		e.wantOwnedType(t, short, "epic")
	})
}

// unreadable is a tracker whose issues can be searched but not read.
type unreadable struct{ *trackertest.Tracker }

func (unreadable) Issue(context.Context, string) (tracker.Issue, error) {
	return tracker.Issue{}, errors.New("cannot read")
}
