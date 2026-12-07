package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
	"github.com/AindriuB/rig/internal/workflow"
)

const orphanWF = `{"name":"x","version":1,"initial":"a",
 "states":{"a":{},"o":{},"z":{"final":true}},
 "transitions":[{"from":"a","to":"z"},{"from":"o","to":"z"}],
 "findings":{"severities":["p1"]}}`

const smallWF = `{"name":"small","version":1,"initial":"a",
 "states":{"a":{},"z":{"final":true}},
 "transitions":[{"from":"a","to":"z"}],
 "findings":{"severities":["p1"]}}`

const bothWF = `{"name":"both","version":1,"initial":"active",
 "states":{"active":{},"stopped":{},"z":{"final":true}},
 "transitions":[{"from":"active","to":"stopped"},{"from":"stopped","to":"z"}],
 "findings":{"severities":["p1"]}}`

func TestWorkflowExplain(t *testing.T) {
	a, out, errOut := wfApp(t, memstore.New(store.Options{}), "basic", "")
	if code := a.run(ctx, []string{"workflow", "explain"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"open: initial", "dropped: final, drop", "done: final", "open -> active: no conditions", "any state -> stopped"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	a, out, _ = wfApp(t, memstore.New(store.Options{}), "basic", "")
	if code := a.run(ctx, []string{"workflow", "explain", "--json"}); code != 0 {
		t.Fatal(code)
	}
	var got struct {
		Initial string `json:"initial"`
		States  []struct {
			Name string `json:"name"`
			Drop bool   `json:"drop"`
		} `json:"states"`
		Moves []struct {
			Sentence string `json:"sentence"`
		} `json:"moves"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Initial != "open" || len(got.States) != 5 || len(got.Moves) != 5 {
		t.Errorf("json: %v %+v", err, got)
	}
}

func TestWorkflowTry(t *testing.T) {
	a, out, errOut := wfApp(t, memstore.New(store.Options{}), "basic", "")
	if code := a.run(ctx, []string{"workflow", "try"}); code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	if strings.Contains(out.String(), "unreachable") || !strings.Contains(out.String(), "open -> active: ok") {
		t.Errorf("output:\n%s", out)
	}
	dir := t.TempDir()
	file := writeWF(t, dir, "orphan.json", orphanWF)
	a, out, _ = wfApp(t, memstore.New(store.Options{}), "basic", "")
	if code := a.run(ctx, []string{"workflow", "try", file}); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "state o: no move reaches it") {
		t.Errorf("output:\n%s", out)
	}
}

func TestWorkflowTryAssumedNamed(t *testing.T) {
	a, out, errOut := wfApp(t, memstore.New(store.Options{}), "basic", "")
	data, ok := workflow.Template("kit-loop")
	if !ok {
		t.Fatal("no kit-loop template")
	}
	file := writeWF(t, t.TempDir(), "kit.json", string(data))
	if code := a.run(ctx, []string{"workflow", "try", file}); code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	if !strings.Contains(out.String(), "assumed gates:") {
		t.Errorf("no assumed gate named:\n%s", out)
	}
}

// TestWorkflowTryOpensNoStore: try never opens the repository's store (AC4).
func TestWorkflowTryOpensNoStore(t *testing.T) {
	a, _, errOut := wfApp(t, nil, "basic", "")
	a.store = func(context.Context, string) (store.Store, error) {
		t.Error("try opened the repository's store")
		return nil, errors.New("no store")
	}
	if code := a.run(ctx, []string{"workflow", "try"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
}

func TestWorkflowDiff(t *testing.T) {
	st := memstore.New(store.Options{})
	if _, err := st.CreateTask(ctx, store.NewTask{Slug: "stays", Title: "t", Initial: "active"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(ctx, store.NewTask{Slug: "strand-me", Title: "t", Initial: "stopped"}); err != nil {
		t.Fatal(err)
	}
	file := writeWF(t, t.TempDir(), "small.json", smallWF)
	a, out, errOut := wfApp(t, st, "basic", "")
	if code := a.run(ctx, []string{"workflow", "diff", file}); code != 1 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "strand-me ") || !strings.HasPrefix(lines[1], "stays ") {
		t.Errorf("output:\n%s", out)
	}
	// Nothing stranded by a file that keeps both states.
	both := writeWF(t, t.TempDir(), "both.json", bothWF)
	a, out, errOut = wfApp(t, st, "basic", "")
	if code := a.run(ctx, []string{"workflow", "diff", both}); code != 0 {
		t.Errorf("exit %d: %s%s", code, out, errOut)
	}
}

const budgetWF = `{"name":"bud","version":1,"initial":"a",
 "states":{"a":{},"z":{"final":true}},
 "transitions":[{"from":"a","to":"z"}],
 "counters":["restarts"],"budgets":{"restarts":3},
 "findings":{"severities":["p1"]}}`

// TestWorkflowBudgetsOutput: show and explain state a budget on an uncounted
// counter, in plain and JSON form; --tree and --graph still render.
func TestWorkflowBudgetsOutput(t *testing.T) {
	file := writeWF(t, t.TempDir(), "bud.json", budgetWF)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"show", []string{"show"}, "budget restarts: 3"},
		{"explain", []string{"explain"}, "budgets:\n  counter restarts may be spent 3 times"},
		{"show-json", []string{"show", "--json"}, `"restarts": 3`},
		{"explain-json", []string{"explain", "--json"}, `"budgets"`},
		{"tree", []string{"show", "--tree"}, "a"},
		{"graph", []string{"show", "--graph"}, "a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, out, errOut := wfApp(t, memstore.New(store.Options{}), file, "")
			if code := a.run(ctx, append([]string{"workflow"}, c.args...)); code != 0 {
				t.Fatalf("exit %d: %s", code, errOut)
			}
			if !strings.Contains(out.String(), c.want) {
				t.Errorf("lacks %q:\n%s", c.want, out)
			}
		})
	}
}
