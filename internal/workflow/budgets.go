package workflow

import (
	"fmt"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
)

// BudgetStatus is one budgeted counter's standing for a task.
type BudgetStatus struct {
	Counter string `json:"counter"`
	Spent   int    `json:"spent"`
	Cap     int    `json:"cap"`
	Left    int    `json:"left"`
}

// Budget returns the cap on counter, and whether it has one.
func (w *Workflow) Budget(counter string) (limit int, ok bool) {
	limit, ok = w.BudgetCaps[counter]
	return limit, ok
}

// Budgets returns the standing of every budget for t, in counter-name order.
func (w *Workflow) Budgets(t store.Task) []BudgetStatus {
	out := make([]BudgetStatus, 0, len(w.BudgetCaps))
	for _, c := range sortedKeys(w.BudgetCaps) {
		spent, limit := t.Counters[c], w.BudgetCaps[c]
		out = append(out, BudgetStatus{Counter: c, Spent: spent, Cap: limit, Left: max(limit-spent, 0)})
	}
	return out
}

// SpendAllowed returns nil while t has spent less than counter's cap, or when
// counter has no budget, and a cap-reached error at the cap.
func (w *Workflow) SpendAllowed(t store.Task, counter string) error {
	limit, ok := w.Budget(counter)
	if !ok || t.Counters[counter] < limit {
		return nil
	}
	return errcode.New(errcode.CapReached, fmt.Errorf("budget %s is spent: %d of %d", counter, t.Counters[counter], limit))
}
