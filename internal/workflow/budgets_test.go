package workflow

import (
	"errors"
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
	allowed := func(t *testing.T, rs []GateResult) {
		t.Helper()
		for _, r := range rs {
			if !r.OK {
				t.Fatalf("allowed move refused: %+v", r)
			}
		}
	}
	t.Run("below cap allowed", func(t *testing.T) { allowed(t, w.Check(ctx, Env{}, at(3), nil, counting, Args{})) })
	t.Run("unbudgeted counter allowed", func(t *testing.T) { allowed(t, w.Check(ctx, Env{}, at(4), nil, unbudgeted, Args{})) })
	t.Run("refused at cap", func(t *testing.T) {
		rs := w.Check(ctx, Env{}, at(4), nil, counting, Args{})
		if len(rs) != 1 || rs[0].OK || rs[0].Gate != "budget" || rs[0].Code != errcode.CapReached ||
			!strings.Contains(rs[0].Message, "budget rounds is spent: 4 of 4") {
			t.Fatalf("results = %+v", rs)
		}
	})
}

func TestBudgetValidate(t *testing.T) {
	w := budgetWorkflow(t)
	w.BudgetCaps = map[string]int{"ghost": 2, "rounds": 0, "other": 1}
	var got []string
	for _, p := range w.Validate() {
		got = append(got, p.Path)
	}
	if strings.Join(got, ",") != "budgets.ghost,budgets.rounds" {
		t.Fatalf("problem paths = %v", got)
	}
}

func TestBudgetStatusAndSpend(t *testing.T) {
	w := budgetWorkflow(t)
	task := store.Task{Counters: map[string]int{"rounds": 3, "other": 5}}
	t.Run("status", func(t *testing.T) {
		if got := w.Budgets(task); len(got) != 1 || got[0] != (BudgetStatus{Counter: "rounds", Spent: 3, Cap: 4, Left: 1}) {
			t.Fatalf("budgets = %+v", got)
		}
	})
	t.Run("spend", func(t *testing.T) {
		if err := w.SpendAllowed(task, "rounds"); err != nil {
			t.Fatal(err)
		}
		if err := w.SpendAllowed(task, "other"); err != nil {
			t.Fatalf("unbudgeted counter refused: %v", err)
		}
		task.Counters["rounds"] = 4
		err := w.SpendAllowed(task, "rounds")
		var ec *errcode.Error
		if !errors.As(err, &ec) || ec.Code != errcode.CapReached {
			t.Fatalf("err = %v", err)
		}
		if got := w.Budgets(task)[0].Left; got != 0 {
			t.Fatalf("left = %d", got)
		}
	})
}

func TestBudgetExplainAndTry(t *testing.T) {
	w := budgetWorkflow(t)
	t.Run("explain", func(t *testing.T) {
		if ex := w.Explain(); len(ex.Budgets) != 1 || ex.Budgets[0].Cap != 4 || !strings.Contains(ex.Moves[0].Sentence, "budget of 4") {
			t.Fatalf("explain = %+v", ex)
		}
	})
	t.Run("try", func(t *testing.T) {
		rep := tryFile(t, `{
  "name": "bt", "version": 1, "initial": "a",
  "states": {"a": {}, "b": {}, "c": {}},
  "counters": ["rounds"], "budgets": {"rounds": 1},
  "transitions": [
    {"from": "a", "to": "b", "count": "rounds"},
    {"from": "b", "to": "c", "count": "rounds"}
  ],
  "findings": {"severities": ["P1"]}
}`)
		if len(rep.Moves) != 2 || rep.Moves[1].Status != MoveUnreachable || !strings.Contains(rep.Moves[1].Why, "budget rounds is spent: 1 of 1") {
			t.Fatalf("moves = %+v", rep.Moves)
		}
	})
}
