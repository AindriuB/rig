package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/secret"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/tracker"
	jiratracker "github.com/AindriuB/rig/internal/tracker/jira"
)

// handEnv has tasks for issues 1, 2 and 3, linked by hand and none of them
// under a parent on the tracker; the task for 2 is under the task for 1.
func handEnv(t *testing.T) (e *trkEnv, s *scripted, child, one, three string) {
	t.Helper()
	e = newTrkEnv(t, ghCfg())
	s = &scripted{issues: map[string]tracker.Issue{}, errs: map[string]error{}}
	e.tr = s
	for _, k := range []string{"1", "2", "3", "8"} {
		is := issue(k, "Issue "+k)
		is.Rev = "r" + k
		s.issues[k] = is
	}
	link := func(slug, key string) string {
		v := e.mkTask(slug)
		e.must("task", "link", v.Short, key)
		return v.Short
	}
	one, child, three = link("one", "1"), link("child", "2"), link("three", "3")
	e.must("task", "parent", child, one)
	return e, s, child, one, three
}

func (e *trkEnv) must(args ...string) {
	e.t.Helper()
	if code := e.run(args...); code != 0 {
		e.t.Fatalf("%v: exit %d: %s", args, code, e.err.String())
	}
}

// under puts the scripted issue key under the issue parent, or under none.
func (s *scripted) under(key, parent string) {
	is := s.issues[key]
	is.Parent, is.Foreign = nil, ""
	if parent != "" {
		is.Parent = &tracker.IssueRef{Key: parent}
	}
	s.issues[key] = is
}

// warnings refreshes ref with and without --dry-run, checks both give the same
// warnings and status and write nothing, and returns the warnings.
func (e *trkEnv) warnings(ref string) []string {
	e.t.Helper()
	before := e.eventCount(ref)
	dry := e.refreshParent(ref, "--dry-run").Tasks[0]
	got := e.refreshParent(ref).Tasks[0]
	if !slices.Equal(dry.Warnings, got.Warnings) || dry.Status != "unchanged" || got.Status != "unchanged" || len(got.Changed) != 0 {
		e.t.Fatalf("dry %+v, real %+v", dry, got)
	}
	if n := e.eventCount(ref); n != before {
		e.t.Fatalf("refresh wrote %d events", n-before)
	}
	return got.Warnings
}

func (e *trkEnv) noWarning(ref string) {
	e.t.Helper()
	if w := e.warnings(ref); len(w) != 0 {
		e.t.Fatalf("warnings %q", w)
	}
}

// oneWarning wants one warning holding every want and no unwanted substring.
func (e *trkEnv) oneWarning(ref string, want []string, unwanted ...string) {
	e.t.Helper()
	got := e.warnings(ref)
	if len(got) != 1 {
		e.t.Fatalf("warnings %q, want one", got)
	}
	for _, s := range want {
		if !strings.Contains(got[0], s) {
			e.t.Fatalf("warning %q lacks %q", got[0], s)
		}
	}
	for _, s := range unwanted {
		if strings.Contains(got[0], s) {
			e.t.Fatalf("warning %q has %q", got[0], s)
		}
	}
}

func (e *trkEnv) gone(ref string) {
	e.t.Helper()
	e.oneWarning(ref, []string{"is now under no parent", "rig task parent " + ref + " none"})
}

func (e *trkEnv) events(ref string) []store.Event {
	e.t.Helper()
	evs, err := e.st().Events(ctx, ref)
	if err != nil {
		e.t.Fatal(err)
	}
	return evs
}

// sentParent reads the `parent` field of a tracker-sync or created event.
func sentParent(t *testing.T, ev store.Event) map[string]string {
	t.Helper()
	data := ev.Data
	if ev.Kind == store.KindCreated { // its top-level parent is a task id
		var c struct {
			Snapshot json.RawMessage `json:"snapshot"`
		}
		if err := json.Unmarshal(data, &c); err != nil {
			t.Fatal(err)
		}
		data = c.Snapshot
	}
	var d struct {
		Parent map[string]string `json:"parent"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	return d.Parent
}

func TestParentWarnNeverSeenIsSilent(t *testing.T) {
	e, _, child, _, _ := handEnv(t)
	for range 2 {
		e.noWarning(child)
	}
}

func TestParentWarnPendingAttach(t *testing.T) {
	e, _, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	e.oneWarning(story, []string{"rig tracker push " + story}, "rig task parent")
	e.pushJSON(t, 0, story)
	// This refresh may record the revision the attach changed.
	if got := e.refreshParent(story).Tasks[0]; len(got.Warnings) != 0 {
		t.Fatalf("after the push: %+v", got)
	}
}

// A parent the tracker showed, then dropped, is warned about however rig
// learned of it.
func TestParentWarnSeenThenGone(t *testing.T) {
	t.Run("intake, and after another parent", func(t *testing.T) {
		e, s, child, _, _ := parentEnv(t)
		s.under("2", "")
		e.gone(child)
		s.under("2", "3")
		e.refreshParent(child)
		s.under("2", "")
		e.gone(child)
	})
	t.Run("link", func(t *testing.T) {
		e, s, _, _, _ := parentEnv(t)
		s.issues["4"] = issue("4", "Four")
		s.under("4", "1")
		v := e.mkTask("four")
		e.must("task", "link", v.Short, "4")
		s.under("4", "")
		e.gone(v.Short)
	})
	t.Run("push", func(t *testing.T) {
		e, _, story := attachEnv(t)
		e.pushJSON(t, 0, story)
		e.noWarning(story)
		e.tr = &orphaned{e.fk}
		e.gone(story)
	})
	t.Run("refresh that sets the parent", func(t *testing.T) {
		e, s, _, _, three := parentEnv(t)
		s.under("3", "1")
		e.refreshParent(three)
		s.under("3", "")
		e.gone(three)
	})
	t.Run("repeated link that sets the parent", func(t *testing.T) {
		e, s, child, _, _ := handEnv(t)
		e.must("task", "parent", child, "none")
		e.must("task", "unlink", child)
		e.must("task", "link", child, "2")
		s.under("2", "1")
		e.must("task", "link", child, "2")
		s.under("2", "")
		e.gone(child)
	})
	t.Run("repeated link that also changes the snapshot", func(t *testing.T) {
		e, s, child, _, _ := handEnv(t)
		e.must("task", "parent", child, "none")
		e.must("task", "unlink", child)
		e.must("task", "link", child, "2")
		s.under("2", "1")
		is := s.issues["2"]
		is.Rev = "r2b"
		s.issues["2"] = is
		e.must("task", "link", child, "2")
		s.under("2", "")
		e.gone(child)
	})
	t.Run("set by hand and found by refresh", func(t *testing.T) {
		e, s, child, one, three := handEnv(t)
		s.under("2", "1")
		e.refreshParent(child)
		s.under("2", "")
		e.gone(child)
		// The parent task's new issue was never the parent.
		e.must("task", "unlink", three)
		e.must("task", "link", one, "3")
		e.noWarning(child)
		// Nor is the old one once the task itself is linked elsewhere.
		e.must("task", "link", one, "1")
		e.gone(child)
		e.must("task", "link", child, "8")
		e.noWarning(child)
	})
}

// orphaned is a tracker whose issues are under no parent.
type orphaned struct{ tracker.Tracker }

func (o *orphaned) Issue(ctx context.Context, k string) (tracker.Issue, error) {
	is, err := o.Tracker.Issue(ctx, k)
	is.Parent = nil
	return is, err
}

// shown is a tracker whose issues are under parent, or under none, and have the
// revision rev when it is set.
type shown struct {
	tracker.Tracker
	parent, rev string
}

func (s *shown) Issue(ctx context.Context, k string) (tracker.Issue, error) {
	is, err := s.Tracker.Issue(ctx, k)
	is.Parent = nil
	if s.parent != "" {
		is.Parent = &tracker.IssueRef{Key: s.parent}
	}
	if s.rev != "" {
		is.Rev = s.rev
	}
	return is, err
}

// A pending attach is advised even after the tracker showed the parent.
func TestParentWarnPendingBeforeSeen(t *testing.T) {
	e, epic, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	e.tr = &shown{e.fk, e.linkOf(epic).Key, "new"}
	e.refreshParent(story)
	e.tr = &shown{e.fk, "", "new"}
	e.oneWarning(story, []string{"rig tracker push " + story}, "rig task parent")
}

// The first refresh that finds a hand-set parent on the tracker records it.
func TestParentWarnRecordsFoundParent(t *testing.T) {
	e, s, child, _, _ := handEnv(t)
	s.under("2", "1")
	before := e.events(child)
	if got := e.refreshParent(child, "--dry-run").Tasks[0]; len(got.Warnings) != 0 || e.eventCount(child) != len(before) {
		t.Fatalf("dry run: %+v", got)
	}
	got := e.refreshParent(child).Tasks[0]
	if got.Status != "unchanged" || len(got.Changed) != 0 || len(got.Warnings) != 0 {
		t.Fatalf("%+v", got)
	}
	added := e.events(child)[len(before):]
	if len(added) != 1 || added[0].Kind != store.KindTrackerSync {
		t.Fatalf("added %+v", added)
	}
	want := map[string]string{"kind": "github", "host": "github.com", "project": "acme/rig", "child": "2", "issue": "1"}
	if p := sentParent(t, added[0]); !reflect.DeepEqual(p, want) {
		t.Fatalf("parent %v, want %v", p, want)
	}
	var sync, last store.TrackerSyncData
	for _, ev := range before {
		if ev.Kind == store.KindTrackerSync {
			if err := json.Unmarshal(ev.Data, &last); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := json.Unmarshal(added[0].Data, &sync); err != nil {
		t.Fatal(err)
	}
	if sync.Rev != "r2" || len(sync.Values) == 0 || !reflect.DeepEqual(sync.Values, last.Values) {
		t.Fatalf("snapshot %+v, want %+v", sync, last)
	}
	e.noWarning(child)
}

// The parent alone is not recorded while the attach is pending, though the
// tracker shows it with an unchanged revision.
func TestParentWarnPendingRecordsNoParent(t *testing.T) {
	e, epic, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	e.refreshParent(story)
	e.tr = &shown{Tracker: e.fk, parent: e.linkOf(epic).Key}
	e.noWarning(story)
}

func TestParentWarnRecordsNothingWhenPendingOrPushed(t *testing.T) {
	e, epic, story := attachEnv(t)
	e.fk.CreateAttachFailN = 2
	e.pushJSON(t, 2, story)
	if err := e.fk.AttachParent(ctx, e.linkOf(story).Key, e.linkOf(epic).Key); err != nil {
		t.Fatal(err)
	}
	// The fake's attach may change the revision, which the first refresh records.
	e.refreshParent(story)
	n := e.eventCount(story)
	e.noWarning(story)
	if e.eventCount(story) != n {
		t.Fatal("wrote")
	}

	p, _, pushed := attachEnv(t)
	p.pushJSON(t, 0, pushed)
	p.noWarning(pushed)
}

func TestParentWarnOtherParent(t *testing.T) {
	e, s, child, one, three := handEnv(t)
	s.under("2", "3")
	e.oneWarning(child, []string{"2 is under 3", "parent is 1", "task " + one, "rig task parent " + child + " " + three}, "now")
	is := s.issues["2"]
	is.Parent, is.Foreign = nil, "acme/other#4"
	s.issues["2"] = is
	e.oneWarning(child, []string{"2 is under acme/other#4", "parent is 1", "rig task parent " + child + " none"}, "now")
	s.under("2", "1")
	e.refreshParent(child)
	s.under("2", "3")
	e.oneWarning(child, []string{"2 is now under 3", "rig task parent " + child + " " + three})
}

// capsTracker answers Capabilities with its own values.
type capsTracker struct {
	tracker.Tracker
	caps tracker.Caps
	err  error
}

func (c *capsTracker) Capabilities(context.Context) (tracker.Caps, error) { return c.caps, c.err }

func TestParentWarnCapabilityLookup(t *testing.T) {
	unchecked := []string{"not checked", "caps boom"}
	t.Run("seen", func(t *testing.T) {
		e, s, child, _, _ := parentEnv(t)
		s.under("2", "")
		e.tr = &capsTracker{Tracker: s, err: errors.New("caps boom")}
		e.oneWarning(child, unchecked, "rig task", "rig tracker")
		e.tr = &capsTracker{Tracker: s}
		e.noWarning(child)
	})
	t.Run("pending", func(t *testing.T) {
		e, _, story := attachEnv(t)
		e.fk.CreateAttachFailN = 2
		e.pushJSON(t, 2, story)
		e.tr = &capsTracker{Tracker: e.fk, err: errors.New("caps boom")}
		e.oneWarning(story, unchecked, "rig task", "rig tracker")
		e.tr = &capsTracker{Tracker: e.fk}
		e.noWarning(story)
	})
	t.Run("neither", func(t *testing.T) {
		e, s, child, _, _ := handEnv(t)
		e.tr = &capsTracker{Tracker: s, err: errors.New("caps boom")}
		e.noWarning(child)
	})
}

// parentStub puts a glab on PATH: issue 2 is under issue 1. A file beside it
// named grouperr, noitem or noweburl changes one answer.
func parentStub(t *testing.T) (e *trkEnv, child string, flag func(string, bool), groupCalls func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub glab is a shell script")
	}
	bin := t.TempDir()
	script := `#!/bin/sh
dir=$(dirname "$0")
case "$*" in
*graphql)
  body=$(cat)
  case "$body" in
  *widgetDefinitions*) echo '{"data":{"project":{"workItemTypes":{"nodes":[{"widgetDefinitions":[{"type":"HIERARCHY"}]}]}}}}' ;;
  *RigGroup*) echo x >>"$dir/groupcalls"
    if [ -f "$dir/grouperr" ]; then echo '{"errors":[{"message":"group boom"}]}'; else echo '{"data":{"project":{"group":{"fullPath":"grp/sub"}}}}'; fi ;;
  *'"iid":"2"'*)
    if [ -f "$dir/noitem" ]; then echo '{"data":{"project":{"workItems":{"nodes":[]}}}}'; exit 0; fi
    url=',"webUrl":"https://gitlab.com/grp/sub/proj/-/issues/1"'
    if [ -f "$dir/noweburl" ]; then url=',"workItemType":{"name":"Epic"}'; fi
    echo '{"data":{"project":{"workItems":{"nodes":[{"widgets":[{"type":"HIERARCHY","parent":{"iid":"1"'"$url"'}}]}]}}}}' ;;
  *) echo '{"data":{"project":{"workItems":{"nodes":[{"widgets":[]}]}}}}' ;;
  esac ;;
*/issues/1) echo '{"iid":1,"title":"one","state":"opened"}' ;;
*/issues/2) echo '{"iid":2,"title":"two","state":"opened"}' ;;
*projects/grp%2Fsub%2Fproj*) echo '{"web_url":"https://gitlab.com/grp/sub/proj"}' ;;
*user*) echo '{"username":"tester"}' ;;
*) echo "stub: unexpected: $*" >&2; exit 99 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "glab"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e = newTrkEnv(t, map[string]any{"kind": "gitlab", "url": "https://gitlab.com", "project": "grp/sub/proj"})
	e.a.tracker = nil // the real adapter, over the stub glab
	for _, key := range []string{"1", "2"} {
		var out pulled
		e.out.Reset()
		if code := e.json(&out, "tracker", "pull", key); code != 0 {
			t.Fatalf("pull %s: exit %d: %s", key, code, e.err.String())
		}
		child = out.Items[0].Task.Short
	}
	if e.parentOf(child) == "" {
		t.Fatal("the task for 2 has no parent")
	}
	flag = func(name string, on bool) {
		t.Helper()
		path := filepath.Join(bin, name)
		var err error
		if on {
			err = os.WriteFile(path, nil, 0o600)
		} else {
			err = os.Remove(path)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	groupCalls = func() int {
		b, _ := os.ReadFile(filepath.Join(bin, "groupcalls"))
		return strings.Count(string(b), "x")
	}
	return e, child, flag, groupCalls
}

func (e *trkEnv) failedRefresh(args ...string) parentRefresh {
	e.t.Helper()
	var out parentRefresh
	e.out.Reset()
	if code := e.json(&out, append([]string{"tracker", "refresh"}, args...)...); code != 2 {
		e.t.Fatalf("refresh %v: exit %d: %s", args, code, e.out.String())
	}
	for _, r := range out.Tasks {
		if r.Status != "error" || len(r.Warnings) != 0 {
			e.t.Fatalf("%+v", r)
		}
	}
	return out
}

func TestParentWarnGitLabGroupLookupError(t *testing.T) {
	e, child, flag, groupCalls := parentStub(t)
	n, before := e.eventCount(child), groupCalls()
	flag("grouperr", true)
	if out := e.failedRefresh("--all"); len(out.Tasks) != 2 {
		t.Fatalf("%+v", out)
	}
	if e.eventCount(child) != n || groupCalls()-before != 2 {
		t.Fatalf("%d events, %d group lookups", e.eventCount(child)-n, groupCalls()-before)
	}
	flag("grouperr", false)
	e.noWarning(child)
}

func TestParentWarnGitLabUnreadableParent(t *testing.T) {
	e, child, flag, _ := parentStub(t)
	flag("noitem", true)
	n := e.eventCount(child)
	e.failedRefresh(child)
	if e.eventCount(child) != n {
		t.Fatal("wrote")
	}
	flag("noitem", false)
	flag("noweburl", true)
	e.oneWarning(child, []string{"under epic #1"})
}

func TestParentWarnJiraParentKeyChanged(t *testing.T) {
	e := newTrkEnv(t, map[string]any{"kind": "jira", "url": "https://acme.example.com", "project": "AB"})
	_ = e.stores[storeKeychain].Set(ctx, "jira:acme.example.com", secret.Secret{User: "me@example.com", Token: "t"})
	s := &scripted{issues: map[string]tracker.Issue{"AB-1": issue("AB-1", "Parent"), "AB-2": issue("AB-2", "Child")}, errs: map[string]error{}}
	e.tr = s
	s.under("AB-2", "AB-1")
	var short []string
	for _, key := range []string{"AB-1", "AB-2"} {
		var out pulled
		e.out.Reset()
		if code := e.json(&out, "tracker", "pull", key); code != 0 {
			t.Fatalf("pull %s: %s", key, e.err.String())
		}
		short = append(short, out.Items[0].Task.Short)
	}
	one, child := short[0], short[1]
	s.under("AB-2", "B-7")
	s.errs["AB-1"] = &jiratracker.MovedError{Asked: "AB-1", Got: "B-7"}
	e.oneWarning(child, []string{"B-7", "rig task link " + one + " B-7"}, "rig task parent")
	s.errs["AB-1"] = errors.New("read boom")
	e.oneWarning(child, []string{"not checked", "read boom"}, "rig task")
}

func TestParentWarnCycle(t *testing.T) {
	e, s, child, _, three := parentEnv(t)
	e.must("task", "parent", three, child)
	s.under("2", "3")
	e.oneWarning(child, []string{"under 3", "parent is 1", "cycle"}, "rig task")
}

func TestParentWarnParentChangedDuringRead(t *testing.T) {
	e, s, child, _, three := parentEnv(t)
	s.under("2", "3")
	r := &relinking{Tracker: s, key: "2"}
	r.relink = func() {
		e.must("task", "parent", child, three)
		e.out.Reset()
	}
	e.tr = r
	if got := e.refreshParent(child).Tasks[0]; len(got.Warnings) != 0 {
		t.Fatalf("%+v", got)
	}
}

// olderTask writes the log an older rig wrote for issue 2: its snapshot has no
// parent field.
func olderTask(t *testing.T, e *trkEnv, parent, parentKey string) string {
	t.Helper()
	probe, err := e.st().Task(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := e.st().CreateTask(ctx, store.NewTask{
		Slug: "older", Title: "Two", Workflow: probe.Workflow, Initial: probe.State, Parent: parent,
		External: &store.External{Kind: "github", Host: "github.com", Project: "acme/rig", Key: "2",
			Owned: []string{"title"}, ParentKey: parentKey},
		Snapshot: map[string]any{"title": "Issue 2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk.Short
}

func TestParentWarnIntakeRecordsParent(t *testing.T) {
	e, _, child, _, _ := parentEnv(t)
	p := sentParent(t, e.events(child)[0])
	if p["child"] != "2" || p["issue"] != "1" {
		t.Fatalf("created parent %v", p)
	}
}

func TestParentWarnOlderLog(t *testing.T) {
	older := func(t *testing.T, parentKey string) (*trkEnv, string, string) {
		t.Helper()
		e, _, child, one, _ := handEnv(t)
		e.must("task", "unlink", child)
		child = olderTask(t, e, one, parentKey)
		e.refreshParent(child) // writes any snapshot difference
		return e, child, one
	}
	t.Run("parentKey", func(t *testing.T) {
		e, child, one := older(t, "1")
		e.gone(child)
		// parentKey names the issue, so a link event of the parent task does not matter.
		e.must("task", "link", one, "8")
		e.must("task", "link", one, "1")
		e.gone(child)
	})
	t.Run("created event", func(t *testing.T) {
		e, child, one := older(t, "")
		e.gone(child)
		e.must("task", "link", one, "8")
		e.noWarning(child)
		e.must("task", "link", one, "1")
		e.noWarning(child)
	})
}

func TestParentWarnSyncWithoutFieldKeepsSeen(t *testing.T) {
	e, s, child, _, _ := handEnv(t)
	s.under("2", "1")
	e.refreshParent(child)
	tk, err := e.st().Task(ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st().Update(ctx, child, func(store.Task, []store.Finding) ([]store.Event, error) {
		ev, err := store.NewEvent(store.KindTrackerSync, store.TrackerSyncData{Rev: tk.External.Rev, Values: tk.External.Snapshot})
		return []store.Event{ev}, err
	}); err != nil {
		t.Fatal(err)
	}
	s.under("2", "")
	e.gone(child)
}

func TestParentWarnOtherProjectParentNeverSeen(t *testing.T) {
	e, s, child, one, _ := parentEnv(t)
	e.globalConfig(map[string]any{"tracker": map[string]any{"kind": "github", "project": "acme/other"}})
	e.must("task", "link", one, "1")
	e.globalConfig(map[string]any{"tracker": ghCfg()})
	s.under("2", "")
	e.noWarning(child)
}

// The old Jira parent cannot be read, so the warning says where the issue is now.
func TestFollowUp155ParentNotCheckedNamesNewKey(t *testing.T) {
	for name, readErr := range map[string]error{"not found": tracker.ErrNotFound, "other error": errors.New("read boom")} {
		t.Run(name, func(t *testing.T) {
			e := newTrkEnv(t, map[string]any{"kind": "jira", "url": "https://acme.example.com", "project": "AB"})
			_ = e.stores[storeKeychain].Set(ctx, "jira:acme.example.com", secret.Secret{User: "me@example.com", Token: "not-a-real-token"})
			s := &scripted{issues: map[string]tracker.Issue{"AB-1": issue("AB-1", "Parent"), "AB-2": issue("AB-2", "Child")}, errs: map[string]error{}}
			e.tr = s
			s.under("AB-2", "AB-1")
			var short []string
			for _, key := range []string{"AB-1", "AB-2"} {
				var out pulled
				e.out.Reset()
				if code := e.json(&out, "tracker", "pull", key); code != 0 {
					t.Fatalf("pull %s: %s", key, e.err.String())
				}
				short = append(short, out.Items[0].Task.Short)
			}
			s.under("AB-2", "AB-9")
			s.errs["AB-1"] = readErr
			got := e.warnings(short[1])
			want := "the parent of AB-2 was not checked against AB-1 (task " + short[0] + "): " +
				readErr.Error() + "; the tracker shows AB-2 under AB-9"
			if len(got) != 1 || got[0] != want {
				t.Errorf("warnings %q, want %q", got, want)
			}
		})
	}
}
