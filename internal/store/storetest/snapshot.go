package storetest

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/AindriuB/rig/internal/store"
)

// A snapshot answers as Tasks, Task and Findings do, and a later write does
// not change it.
func testSnapshot(t *testing.T, s store.Store) {
	t.Helper()
	ctx := context.Background()
	a, b := ambiguous(t, s, "AB-1")
	update(t, s, a.ID, []string{store.KindFinding}, store.FindingData{Severity: "high", Summary: "one"})

	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all := mustTasks(t, s)
	if got := snap.Tasks(); !reflect.DeepEqual(got, all) {
		t.Fatalf("Tasks = %+v, want %+v", got, all)
	}
	refs := []string{a.ID, a.Short, a.Slug, b.ID, b.Slug, "AB-1", "ab-1", "nope", ""}
	for _, ref := range refs {
		want, werr := s.Task(ctx, ref)
		got, gerr := snap.Task(ref)
		sameAnswer(t, "Task "+ref, got, gerr, want, werr)
		wantF, werr := s.Findings(ctx, ref)
		gotF, gerr := snap.Findings(ref)
		sameAnswer(t, "Findings "+ref, gotF, gerr, wantF, werr)
	}
	if _, err := snap.Task("AB-1"); !errors.Is(err, store.ErrAmbiguous) {
		t.Fatalf("ambiguous ref: %v", err)
	}

	update(t, s, a.ID, []string{store.KindFinding}, store.FindingData{Severity: "low", Summary: "two"})
	create(t, s, "later")
	if f, err := snap.Findings(a.ID); err != nil || len(f) != 1 || len(snap.Tasks()) != len(all) {
		t.Fatalf("the snapshot changed: %d findings, %d tasks, %v", len(f), len(snap.Tasks()), err)
	}
}

func sameAnswer(t *testing.T, what string, got any, gotErr error, want any, wantErr error) {
	t.Helper()
	msg := func(err error) string {
		if err == nil {
			return ""
		}
		return err.Error()
	}
	if msg(gotErr) != msg(wantErr) || !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %+v, %v; want %+v, %v", what, got, gotErr, want, wantErr)
	}
}
