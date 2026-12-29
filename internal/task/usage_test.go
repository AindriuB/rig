package task

import (
	"context"
	"math"
	"reflect"
	"testing"

	"github.com/AindriuB/rig/internal/store"
)

func count(v int64) *int64 { return &v }

func usageRec(model string, in, out int64) store.UsageData {
	return store.UsageData{Source: "s", Model: model, Session: "x", Tokens: store.UsageTokens{Input: count(in), Output: count(out)}}
}

// recalledStore calls the callback on the task as it is, throws the answer
// away, lets between write, and then updates: a retry after another write.
type recalledStore struct {
	store.Store
	between func()
}

func (s recalledStore) Update(ctx context.Context, ref string, next func(store.Task, []store.Finding) ([]store.Event, error)) (store.Task, error) {
	cur, err := s.Task(ctx, ref)
	if err != nil {
		return store.Task{}, err
	}
	if _, err := next(cur, nil); err != nil {
		return store.Task{}, err
	}
	s.between()
	return s.Store.Update(ctx, ref, next)
}

func TestRecordUsage(t *testing.T) {
	st := newTask(t)
	record := func(st store.Store, d store.UsageData, want bool) store.Task {
		t.Helper()
		after, recorded, err := RecordUsage(bg, st, "x", d)
		if err != nil || recorded != want {
			t.Fatalf("RecordUsage(%+v) = %v, %v, want %v", d, recorded, err, want)
		}
		return after
	}
	events := func() int {
		t.Helper()
		evs, err := st.Events(bg, "x")
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	full := usageRec("m", 10, 20)
	full.Tokens.CacheRead = count(5)
	record(st, full, true)
	n := events()
	// Equal values behind other pointers write nothing.
	same := usageRec("m", 10, 20)
	same.Tokens.CacheRead = count(5)
	record(st, same, false)
	if events() != n {
		t.Fatal("the same values wrote an event")
	}
	lower := usageRec("m", 9, 20)
	after := record(st, lower, true)
	if events() != n+1 || len(after.Usage) != 1 || !reflect.DeepEqual(after.Usage[0], lower) {
		t.Fatalf("replaced: %d events, %+v", events(), after.Usage)
	}
	typed := usageRec("m", 9, 20)
	typed.AgentType = "reviewer"
	record(st, typed, true)

	// The other write makes the values current: the second call finds them.
	next := usageRec("m", 30, 40)
	record(recalledStore{st, func() { record(st, next, true) }}, next, false)
	// The other write changes them: the second call writes.
	record(recalledStore{st, func() { record(st, usageRec("m", 1, 1), true) }}, next, true)
}

func TestUsageRows(t *testing.T) {
	a := usageRec("b-model", 1000, 2000)
	a.Tokens.CacheWrite, a.Tokens.Reasoning = count(1), count(500)
	b := usageRec("b-model", 1, 2)
	b.Session = "y"
	b.Tokens.CacheWrite5m, b.Tokens.CacheWrite1h = count(10), count(1_000_000)
	c := usageRec("a-model", 0, 7)
	c.Tokens.CacheRead = count(0)
	got := UsageRows([]store.UsageData{a, b, c})
	want := [][]string{
		{"model", "input", "cache read", "cache write", "output", "total"},
		{"a-model", "0", "0", "-", "7", "7"},
		{"b-model", "1,001", "-", "1,000,011", "2,002", "1,003,014"},
		{"total", "1,001", "0", "1,000,011", "2,009", "1,003,021"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}

	const top = "9,223,372,036,854,775,807"
	big := usageRec("m", math.MaxInt64, 1)
	other := usageRec("n", 2, 3)
	got = UsageRows([]store.UsageData{big, other})
	want = [][]string{
		{"model", "input", "cache read", "cache write", "output", "total"},
		{"m", top, "-", "-", "1", top},
		{"n", "2", "-", "-", "3", "5"},
		{"total", top, "-", "-", "4", top},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
}
