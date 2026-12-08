package task

import (
	"sync"
	"testing"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/workflow"
)

const spendFlow = `{
  "name": "sp", "version": 1, "initial": "open",
  "states": {"open": {}, "done": {"final": true}},
  "counters": ["restarts"],
  "budgets": {"restarts": 2},
  "transitions": [{"from": "open", "to": "done"}],
  "findings": {"severities": ["P1"]}
}`

// TestSpendTaskLastUnitIsOnce: concurrent spends at the last unit let one
// through; the rest are refused cap-reached and write nothing.
func TestSpendTaskLastUnitIsOnce(t *testing.T) {
	wf, err := workflow.Parse([]byte(spendFlow))
	if err != nil {
		t.Fatal(err)
	}
	st := newTask(t)
	req := SpendRequest{Counter: "restarts", Reason: "r"}
	if _, err := SpendTask(bg, st, wf, "x", req); err != nil {
		t.Fatal(err)
	}
	errs := make([]error, 4)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = SpendTask(bg, st, wf, "x", req)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if code, _ := errcode.Of(err); code != errcode.CapReached {
			t.Fatalf("err = %v, want cap-reached", err)
		}
	}
	got, err := st.Task(bg, "x")
	if err != nil {
		t.Fatal(err)
	}
	if ok != 1 || got.Counters["restarts"] != 2 {
		t.Fatalf("%d succeeded, restarts = %d", ok, got.Counters["restarts"])
	}
}
