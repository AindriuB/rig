package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
)

func dropRun(t *testing.T, st store.Store, wf string, args ...string) (int, string, string) {
	t.Helper()
	a, out, errOut := wfApp(t, st, wf, "")
	code := a.run(ctx, args)
	return code, out.String(), errOut.String()
}

func dropTask(t *testing.T, st store.Store, wf string) {
	t.Helper()
	if code, _, e := dropRun(t, st, wf, "task", "new", "--slug", "alpha", "--title", "Alpha"); code != 0 {
		t.Fatalf("task new: %d %s", code, e)
	}
}

func TestTaskDropBasic(t *testing.T) {
	st := memstore.New(store.Options{})
	dropTask(t, st, "basic")
	var short string
	ts, _ := st.Tasks(ctx, store.TaskFilter{})
	short = ts[0].Short

	if code, _, e := dropRun(t, st, "basic", "task", "drop", "alpha"); code != 2 || !strings.Contains(e, "usage: rig task drop") {
		t.Fatalf("no reason: %d %q", code, e)
	}
	// Short id, slug and ULID all resolve; a move to dropped prints the same.
	code, out, e := dropRun(t, st, "basic", "task", "drop", short, "--reason", "no longer needed")
	if code != 0 || strings.TrimSpace(out) != short+"  dropped" {
		t.Fatalf("drop: %d %q %q", code, out, e)
	}
	if got := transitions(t, st, ts[0].ID); len(got) == 0 || got[len(got)-1].To != "dropped" || got[len(got)-1].Reason != "no longer needed" {
		t.Fatalf("transitions = %+v", got)
	}
	if code, out, _ := dropRun(t, st, "basic", "next"); code != 0 || strings.Contains(out, short) {
		t.Fatalf("next lists a dropped task: %d %q", code, out)
	}
	// Final: refused, same as task move.
	_, _, moveErr := dropRun(t, st, "basic", "task", "move", "alpha", "dropped", "--reason", "x")
	code, _, e = dropRun(t, st, "basic", "task", "drop", "alpha", "--reason", "x")
	if code != 1 || moveErr == "" || strings.ReplaceAll(e, "task drop", "task move") != moveErr {
		t.Fatalf("final: %d %q vs %q", code, e, moveErr)
	}
}

func TestTaskDropJSONMatchesMove(t *testing.T) {
	st1, st2 := memstore.New(store.Options{}), memstore.New(store.Options{})
	dropTask(t, st1, "basic")
	dropTask(t, st2, "basic")
	c1, o1, _ := dropRun(t, st1, "basic", "task", "drop", "alpha", "--reason", "r", "--json")
	c2, o2, _ := dropRun(t, st2, "basic", "task", "move", "alpha", "dropped", "--reason", "r", "--json")
	if c1 != 0 || c2 != 0 || len(o1) == 0 {
		t.Fatalf("exits %d %d", c1, c2)
	}
	// Ids and times differ between the stores; the shape must not.
	if strings.Count(o1, ":") != strings.Count(o2, ":") {
		t.Fatalf("shapes differ:\n%s\n%s", o1, o2)
	}
}

func TestTaskDropNoDropState(t *testing.T) {
	dir := t.TempDir()
	wf := filepath.Join(dir, "w.json")
	if err := os.WriteFile(wf, []byte(`{"name":"w","version":1,"initial":"a","states":{"a":{},"z":{"final":true}},"transitions":[{"from":"a","to":"z"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	st := memstore.New(store.Options{})
	dropTask(t, st, wf)
	code, _, e := dropRun(t, st, wf, "task", "drop", "alpha", "--reason", "r")
	if code != 1 || !strings.Contains(e, `the workflow has no drop state; mark a final state with "drop": true`) {
		t.Fatalf("%d %q", code, e)
	}
	ts, _ := st.Tasks(ctx, store.TaskFilter{})
	if ts[0].State != "a" {
		t.Fatalf("state = %s", ts[0].State)
	}
}

func TestWorkflowValidateDropState(t *testing.T) {
	dir := t.TempDir()
	st := memstore.New(store.Options{})
	mk := func(name, states string) string {
		return writeWF(t, dir, name, `{"name":"w","version":1,"initial":"a","states":{`+states+`},"transitions":[{"from":"a","to":"z"}]}`)
	}
	cases := map[string]string{
		mk("nonfinal.json", `"a":{"drop":true},"z":{"final":true}`):                            "states.a.drop",
		mk("two.json", `"a":{},"y":{"final":true,"drop":true},"z":{"final":true,"drop":true}`): "states.z.drop",
	}
	for f, want := range cases {
		a, out, _ := wfApp(t, st, "basic", "")
		code := a.run(ctx, []string{"workflow", "validate", f})
		if code != 1 || !strings.Contains(out.String(), want) {
			t.Errorf("%s: %d %q, want %s", f, code, out.String(), want)
		}
	}
}
