package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/AindriuB/rig/internal/store"
)

const sha40 = "0123456789abcdef0123456789abcdef01234567"

// updateErr is update that returns the error instead of failing the test.
func updateErr(s store.Store, ref string, kind string, data any) error {
	_, err := s.Update(context.Background(), ref, func(store.Task, []store.Finding) ([]store.Event, error) {
		e, err := store.NewEvent(kind, data)
		if err != nil {
			return nil, err
		}
		return []store.Event{e}, nil
	})
	return err
}

// Two concurrent claims on an unclaimed task: one wins, the other is held.
func testConcurrentClaims(t *testing.T, s store.Store) {
	t.Helper()
	task := create(t, s, "race")
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = updateErr(s, task.ID, store.KindClaim, store.ClaimData{Action: store.ClaimActionClaim, Holder: "h"})
		}()
	}
	wg.Wait()
	ok, held := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, store.ErrClaimHeld):
			held++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || held != 1 {
		t.Fatalf("ok = %d, held = %d, want 1 and 1 (%v)", ok, held, errs)
	}
}

// After a take-over, events carrying the old claim id are refused and the
// new id is accepted.
func testTakeOverFences(t *testing.T, s store.Store) {
	t.Helper()
	task := create(t, s, "fence")
	got := update(t, s, task.ID, []string{store.KindClaim}, store.ClaimData{Action: store.ClaimActionClaim, Holder: "a"})
	oldID := got.Claim.ID
	got = update(t, s, task.ID, []string{store.KindClaim}, store.ClaimData{Action: store.ClaimActionTakeOver, Holder: "b", Prev: oldID})
	newID := got.Claim.ID
	if newID == oldID {
		t.Fatalf("take-over kept claim id %s", oldID)
	}
	before := len(events(t, s, task.ID))
	stale := []struct {
		kind string
		data func(claim string) any
	}{
		{store.KindEval, func(c string) any {
			return store.EvalData{Stage: "verify", Verdict: "pass", Sha: sha40, Claim: c}
		}},
		{store.KindCount, func(c string) any { return store.CountData{Counter: "rounds", By: 1, Claim: c} }},
		{store.KindTransition, func(c string) any { return store.TransitionData{From: "todo", To: "doing", Claim: c} }},
	}
	for _, tc := range stale {
		if err := updateErr(s, task.ID, tc.kind, tc.data(oldID)); !errors.Is(err, store.ErrClaimSuperseded) {
			t.Fatalf("%s with old claim: err = %v, want ErrClaimSuperseded", tc.kind, err)
		}
	}
	if n := len(events(t, s, task.ID)); n != before {
		t.Fatalf("refused events were written: %d events, want %d", n, before)
	}
	for _, tc := range stale {
		if err := updateErr(s, task.ID, tc.kind, tc.data(newID)); err != nil {
			t.Fatalf("%s with new claim: %v", tc.kind, err)
		}
	}
}
