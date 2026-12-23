package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
)

func TestNoteAddAndList(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)

	code, out, e := runIn(a, "note", "add", task.Short, "--kind", "decision", "--text", "first", "--json")
	var n store.Note
	if code != 0 || json.Unmarshal([]byte(out), &n) != nil || n.Task != task.ID || n.Kind != "decision" || n.Text != "first" || n.Short == "" {
		t.Fatalf("add: %d %s %s", code, out, e)
	}
	var raw map[string]any
	_ = json.Unmarshal([]byte(out), &raw)
	for _, k := range []string{"id", "short", "task", "kind", "text", "created"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("note JSON lacks %q", k)
		}
	}
	runIn(a, "note", "add", task.Short, "--kind", "history", "--text", "second")
	runIn(a, "note", "add", task.Short, "--kind", "decision", "--text", "third")
	runIn(a, "note", "add", "--kind", "decision", "--text", "repo")

	texts := func(args ...string) []string {
		t.Helper()
		code, out, e := runIn(a, append([]string{"note", "list", "--json"}, args...)...)
		var ns []store.Note
		if code != 0 || json.Unmarshal([]byte(out), &ns) != nil {
			t.Fatalf("list %v: %d %s %s", args, code, out, e)
		}
		got := []string{}
		for _, x := range ns {
			got = append(got, x.Text)
		}
		return got
	}
	eq := func(got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	eq(texts(task.Short), "third", "second", "first")
	eq(texts(task.Short, "--kind", "decision"), "third", "first")
	eq(texts(task.Short, "--limit", "2"), "third", "second")
	eq(texts("--kind", "none"))
	if all := texts(); len(all) != 4 {
		t.Fatalf("all notes: %v", all)
	}
}

func TestNoteErrors(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	task := newTask(t, st)
	for name, args := range map[string][]string{
		"no kind":     {"note", "add", task.Short, "--text", "x"},
		"no text":     {"note", "add", task.Short, "--kind", "k"},
		"unknown flg": {"note", "add", task.Short, "--kind", "k", "--text", "x", "--bogus"},
		"missing":     {"note", "add", "nope", "--kind", "k", "--text", "x"},
		"too many":    {"note", "add", "a", "b", "--kind", "k", "--text", "x"},
		"bad limit":   {"note", "list", "--limit", "x"},
		"list flag":   {"note", "list", "--bogus"},
		"no sub":      {"note"},
		"unknown sub": {"note", "frob"},
	} {
		if code, _, _ := runIn(a, args...); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
}

func TestNoteSha(t *testing.T) {
	a, _, task, branch, first := staleApp(t)
	if code, out, e := runIn(a, "note", "add", task.Short, "--kind", "k", "--text", "t1", "--sha", first, "--json"); code != 0 || !strings.Contains(out, first) {
		t.Fatalf("add: %d %s %s", code, out, e)
	}
	advance(t, a, branch)
	runIn(a, "note", "add", task.Short, "--kind", "k", "--text", "plain")
	code, out, _ := runIn(a, "note", "list", task.Short)
	if code != 0 || !strings.Contains(out, "t1  stale: older\n") || strings.Contains(out, "plain  stale") {
		t.Errorf("list: %d\n%s", code, out)
	}
	code, out, _ = runIn(a, "note", "list", task.Short, "--json")
	if code != 0 || !strings.Contains(out, `"staleReason": "older"`) || !strings.Contains(out, `"stale": true`) {
		t.Errorf("json: %d %s", code, out)
	}
	for name, args := range map[string]struct {
		args []string
		code int
	}{
		"short":     {[]string{"note", "add", task.Short, "--kind", "k", "--text", "x", "--sha", "abc"}, 2},
		"unknown":   {[]string{"note", "add", task.Short, "--kind", "k", "--text", "x", "--sha", strings.Repeat("a", 40)}, 1},
		"repo note": {[]string{"note", "add", "--kind", "k", "--text", "x", "--sha", first}, 2},
	} {
		if code, _, _ := runIn(a, args.args...); code != args.code {
			t.Errorf("%s: exit %d, want %d", name, code, args.code)
		}
	}
}

func TestNoteShaRefusals(t *testing.T) {
	a, st, task, _, first := staleApp(t)
	for name, tc := range map[string]struct {
		args []string
		code int
		want string
	}{
		"short":     {[]string{"--sha", "abc"}, 2, "usage"},
		"non-hex":   {[]string{"--sha", strings.Repeat("g", 40)}, 2, "usage"},
		"unknown":   {[]string{"--sha", strings.Repeat("a", 40)}, 1, "sha-unknown"},
		"repo note": {[]string{"--sha", first, "--repo", a.cwd}, 2, "usage"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"note", "add", "--kind", "k", "--text", "x", "--json"}, tc.args...)
			if name != "repo note" {
				args = append(args, task.Short)
			}
			code, out, _ := runIn(a, args...)
			if code != tc.code || !strings.Contains(out, `"code":"`+tc.want+`"`) {
				t.Errorf("exit %d, %s", code, out)
			}
		})
	}
	ns, err := st.Notes(ctx, store.NoteFilter{Task: task.ID})
	if err != nil || len(ns) != 0 {
		t.Errorf("notes after refusals: %v %v", ns, err)
	}
}

func TestNoteListMissingObject(t *testing.T) {
	a, st, task, _, _ := staleApp(t)
	if _, err := st.AddNote(ctx, store.Note{Task: task.ID, Kind: "k", Text: "gone", Sha: strings.Repeat("b", 40)}); err != nil {
		t.Fatal(err)
	}
	code, out, e := runIn(a, "note", "list", task.Short)
	if code != 0 || e != "" || !strings.Contains(out, "gone  stale: missing\n") {
		t.Errorf("list: %d %q\n%s", code, e, out)
	}
}

func TestNoteAuditF2EmptyTask(t *testing.T) {
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	code, out, e := runIn(a, "note", "add", "", "--kind", "k", "--text", "t", "--json")
	if code != 2 || !strings.Contains(out, `"code":"usage"`) {
		t.Errorf("empty task: %d %s %s", code, out, e)
	}
	if ns, err := st.Notes(ctx, store.NoteFilter{}); err != nil || len(ns) != 0 {
		t.Errorf("notes after the refusal: %v %v", ns, err)
	}
	if code, out, e := runIn(a, "note", "add", "--kind", "k", "--text", "t"); code != 0 {
		t.Errorf("repository note: %d %s %s", code, out, e)
	}
}
