package main

import (
	"encoding/json"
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
	// A drop by ULID resolves the same task; it uses its own store.
	st2 := memstore.New(store.Options{})
	dropTask(t, st2, "basic")
	ts2, _ := st2.Tasks(ctx, store.TaskFilter{})
	if code, out, e := dropRun(t, st2, "basic", "task", "drop", ts2[0].ID, "--reason", "r"); code != 0 || !strings.Contains(out, "dropped") {
		t.Fatalf("drop by ULID: %d %q %q", code, out, e)
	}
	// Short id and slug resolve too; a move to dropped prints the same.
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
	// Ids and times differ between the stores; everything else must not.
	if n1, n2 := normaliseJSON(t, o1), normaliseJSON(t, o2); n1 != n2 {
		t.Fatalf("outputs differ:\n%s\n%s", n1, n2)
	}
}

// normaliseJSON re-encodes out with every id and time value blanked (id, short, branch, times).
func normaliseJSON(t *testing.T, out string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var walk func(any) any
	walk = func(x any) any {
		switch x := x.(type) {
		case map[string]any:
			for k, e := range x {
				lk := strings.ToLower(k)
				if _, isStr := e.(string); isStr && (lk == "id" || lk == "short" || lk == "branch" || lk == "created" || lk == "updated" || lk == "statesha") {
					x[k] = ""
					continue
				}
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		}
		return x
	}
	b, err := json.Marshal(walk(v))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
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
