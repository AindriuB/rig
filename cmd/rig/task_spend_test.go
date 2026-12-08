package main

import (
	"path/filepath"
	"strings"
	"sync"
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

// TestSpendRecordsAndReports: one spend adds one count with reason and
// actor, and --json says spent, cap and left.
func TestSpendRecordsAndReports(t *testing.T) {
	e := budgetEnv(t)
	r := e.spend(t, "--reason", "head moved", "--actor", "orchestrator")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	d := decodeObj(t, r.out)
	if d["spent"] != float64(1) || d["cap"] != float64(3) || d["left"] != float64(2) {
		t.Fatalf("spend json: %v", d)
	}
	if got := e.counters(t)["restarts"]; got != float64(1) {
		t.Fatalf("restarts = %v", got)
	}
	r = e.rig(t, "task", "spend", "x", "free", "--reason", "r", "--json")
	d = decodeObj(t, r.out)
	if r.code != 0 || d["cap"] != nil || d["left"] != nil || d["spent"] != float64(1) {
		t.Fatalf("unbudgeted: %+v", r)
	}
	// AC7: the log shows the reason on the spend's line, and only there.
	log := e.rig(t, "task", "log", "x")
	var withReason int
	for _, l := range strings.Split(log.out, "\n") {
		if strings.Contains(l, "reason: head moved") {
			withReason++
			if !strings.Contains(l, "orchestrator") {
				t.Fatalf("spend line lacks the actor: %q", l)
			}
		}
	}
	if withReason != 1 {
		t.Fatalf("log:\n%s", log.out)
	}
}

// TestSpendLogEscapesReason: a newline in a reason cannot forge a log line.
func TestSpendLogEscapesReason(t *testing.T) {
	e := budgetEnv(t)
	if r := e.rig(t, "task", "spend", "x", "free", "--reason", "ok\n99  forged"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	for _, l := range strings.Split(e.rig(t, "task", "log", "x").out, "\n") {
		if strings.HasPrefix(l, "99 ") {
			t.Fatalf("forged line: %q", l)
		}
	}
}

func TestSpendNeedsReason(t *testing.T) {
	e := budgetEnv(t)
	r := e.rig(t, "task", "spend", "x", "restarts")
	if r.code != 2 || !strings.Contains(r.errOut, "usage: rig task spend") {
		t.Fatalf("%+v", r)
	}
	if got := e.counters(t)["restarts"]; got != nil && got != float64(0) {
		t.Fatalf("restarts = %v", got)
	}
}

// TestSpendFencing: a claimed task needs the current claim id.
func TestSpendFencing(t *testing.T) {
	e := budgetEnv(t)
	if r := e.spend(t, "--reason", "r"); r.code != 0 {
		t.Fatalf("unclaimed: %+v", r)
	}
	e.claim(t, "x", "--pid", me(), "--session", "a")
	oldID, _ := e.show(t)["id"].(string)
	if r := e.spend(t, "--reason", "r"); r.code != 1 || claimErrCode(t, r) != "claim-held" {
		t.Fatalf("no claim: %+v", r)
	}
	if r := e.spend(t, "--reason", "r", "--claim", oldID); r.code != 0 {
		t.Fatalf("current claim: %+v", r)
	}
	// AC2: the spend event records the claim it was made under.
	evs := decodeList(t, e.rig(t, "task", "log", "x", "--json").out)
	last := evs[len(evs)-1]
	if data, _ := last["data"].(map[string]any); data["claim"] != oldID {
		t.Fatalf("spend claim = %v, want %v", data["claim"], oldID)
	}
	// A new HOME gives a new machine id, so the old holder is not judged live.
	e.env["HOME"] = t.TempDir()
	e.env["USERPROFILE"] = e.env["HOME"]
	if r := e.claim(t, "take-over", "x", "--expect", oldID, "--pid", me(), "--session", "b"); r.code != 0 {
		t.Fatalf("take-over: %+v", r)
	}
	if r := e.spend(t, "--reason", "r", "--claim", oldID); r.code != 1 || claimErrCode(t, r) != "claim-superseded" {
		t.Fatalf("old claim: %+v", r)
	}
	if got := e.counters(t)["restarts"]; got != float64(2) {
		t.Fatalf("restarts = %v", got)
	}
}

// TestSpendConcurrentAtLastUnit: two spends racing for the last unit give one
// success and one cap-reached.
func TestSpendConcurrentAtLastUnit(t *testing.T) {
	e := budgetEnv(t)
	for i := 0; i < 2; i++ {
		if r := e.spend(t, "--reason", "r"); r.code != 0 {
			t.Fatalf("spend %d: %+v", i+1, r)
		}
	}
	res := make([]result, 2)
	var wg sync.WaitGroup
	for i := range res {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i] = e.spend(t, "--reason", "race")
		}()
	}
	wg.Wait()
	ok, capped := 0, 0
	for _, r := range res {
		switch {
		case r.code == 0:
			ok++
		case r.code == 1 && claimErrCode(t, r) == "cap-reached":
			capped++
		}
	}
	if ok != 1 || capped != 1 {
		t.Fatalf("results: %+v", res)
	}
	if got := e.counters(t)["restarts"]; got != float64(3) {
		t.Fatalf("restarts = %v", got)
	}
}

// TestSpendUsageErrors: bad arguments exit 2 and write nothing.
func TestSpendUsageErrors(t *testing.T) {
	cases := map[string][]string{
		"blank reason":    {"task", "spend", "x", "restarts", "--reason", " "},
		"empty reason":    {"task", "spend", "x", "restarts", "--reason", ""},
		"missing counter": {"task", "spend", "x", "--reason", "r"},
		"extra argument":  {"task", "spend", "x", "restarts", "y", "--reason", "r"},
		"not a counter":   {"task", "spend", "x", "nope", "--reason", "r"},
		"unknown flag":    {"task", "spend", "x", "restarts", "--reason", "r", "--bogus"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			e := budgetEnv(t)
			if r := e.rig(t, args...); r.code != 2 {
				t.Fatalf("%+v", r)
			}
			if got := e.counters(t)["restarts"]; got != nil && got != float64(0) {
				t.Fatalf("restarts = %v", got)
			}
		})
	}
}

// TestSpendClaimHeldHidesID: the refusal does not tell a non-holder the id.
func TestSpendClaimHeldHidesID(t *testing.T) {
	e := budgetEnv(t)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	id, _ := e.show(t)["id"].(string)
	r := e.spend(t, "--reason", "r")
	if r.code != 1 || strings.Contains(r.out+r.errOut, id) {
		t.Fatalf("%+v", r)
	}
}
