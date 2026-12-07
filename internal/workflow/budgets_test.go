package workflow

import (
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
)

const budgetFlow = `{
  "name": "bu", "version": 1, "initial": "a",
  "states": {"a": {}, "b": {}},
  "counters": ["rounds", "other"],
  "budgets": {"rounds": 4},
  "transitions": [
    {"from": "a", "to": "b", "count": "rounds"},
    {"from": "b", "to": "a", "count": "other"}
  ],
  "findings": {"severities": ["P1"]}
}`

func budgetWorkflow(t *testing.T) *Workflow {
	t.Helper()
	w, err := Parse([]byte(budgetFlow))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestBudgetCapReached(t *testing.T) {
	w := budgetWorkflow(t)
	counting, unbudgeted := w.AllTransitions[0], w.AllTransitions[1]
	at := func(n int) store.Task {
		return store.Task{State: "a", Counters: map[string]int{"rounds": n, "other": 99}}
	}
	for _, rs := range [][]GateResult{w.Check(ctx, Env{}, at(3), nil, counting, Args{}), w.Check(ctx, Env{}, at(4), nil, unbudgeted, Args{})} {
		for _, r := range rs {
			if !r.OK {
				t.Fatalf("allowed move refused: %+v", r)
			}
		}
	}
	rs := w.Check(ctx, Env{}, at(4), nil, counting, Args{})
	if len(rs) != 1 || rs[0].OK || rs[0].Gate != "budget" || rs[0].Code != errcode.CapReached ||
		!strings.Contains(rs[0].Message, "budget rounds is spent: 4 of 4") {
		t.Fatalf("results = %+v", rs)
	}
}
