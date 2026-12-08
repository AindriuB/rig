package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func budgetEnv(t *testing.T) *cleanEnv {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", "budgets.json"))
	if err != nil {
		t.Fatal(err)
	}
	return newCleanEnv(t, p, false, false)
}

func (e *cleanEnv) rig(t *testing.T, args ...string) result {
	t.Helper()
	return rig(t, e.repo, nil, e.env, args...)
}

func (e *cleanEnv) spend(t *testing.T, args ...string) result {
	t.Helper()
	return e.rig(t, append([]string{"task", "spend", "x", "restarts", "--json"}, args...)...)
}

func (e *cleanEnv) counters(t *testing.T) map[string]any {
	t.Helper()
	r := e.rig(t, "task", "show", "x", "--json")
	if r.code != 0 {
		t.Fatalf("task show: %+v", r)
	}
	c, _ := decodeObj(t, r.out)["counters"].(map[string]any)
	return c
}

// TestSpendCapReached: the third spend of a cap of 3 succeeds, the fourth is
// refused and writes nothing; task count and a counting move are refused alike.
func TestSpendCapReached(t *testing.T) {
	e := budgetEnv(t)
	for i := 0; i < 3; i++ {
		if r := e.spend(t, "--reason", "head moved"); r.code != 0 {
			t.Fatalf("spend %d: %+v", i+1, r)
		}
	}
	r := e.spend(t, "--reason", "head moved")
	if r.code != 1 || claimErrCode(t, r) != "cap-reached" {
		t.Fatalf("fourth spend: %+v", r)
	}
	if got := e.counters(t)["restarts"]; got != float64(3) {
		t.Fatalf("restarts = %v after a refused spend", got)
	}
	r = e.rig(t, "task", "count", "x", "restarts", "--json")
	if r.code != 1 || claimErrCode(t, r) != "cap-reached" {
		t.Fatalf("count at cap: %+v", r)
	}
	r = e.rig(t, "task", "move", "x", "parked", "--json")
	if r.code != 1 || !strings.Contains(r.out, "cap-reached") {
		t.Fatalf("move at cap: %+v", r)
	}
	if got := e.counters(t)["restarts"]; got != float64(3) {
		t.Fatalf("restarts = %v after refused count and move", got)
	}
}

// TestSpendUnbudgetedCounter: a counter with no budget spends without a cap.
func TestSpendUnbudgetedCounter(t *testing.T) {
	e := budgetEnv(t)
	for i := 0; i < 5; i++ {
		if r := e.rig(t, "task", "spend", "x", "free", "--reason", "r", "--json"); r.code != 0 {
			t.Fatalf("spend %d: %+v", i+1, r)
		}
	}
}
