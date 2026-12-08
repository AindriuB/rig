package task

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/AindriuB/rig/internal/claim"
	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
)

var bg = context.Background()

func holder(machine string, pid int, session string) claim.Holder {
	return claim.Holder{Machine: machine, PID: pid, Start: 1, Session: session}
}

// alive reports every process as running since its start time is 1.
func alive(int) (uint64, bool, error) { return 1, true, nil }

// gone reports every process as not running.
func gone(int) (uint64, bool, error) { return 0, false, nil }

func newTask(t *testing.T) store.Store {
	t.Helper()
	s := memstore.New(store.Options{})
	if _, err := s.CreateTask(bg, store.NewTask{Slug: "x", Title: "X", Workflow: store.WorkflowRef{Name: "w", Version: 1}, Initial: "open"}); err != nil {
		t.Fatal(err)
	}
	return s
}

func refusedWith(t *testing.T, err error, code errcode.Code) *ClaimRefusedError {
	t.Helper()
	var r *ClaimRefusedError
	if !errors.As(err, &r) || r.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
	return r
}

func TestClaimRecordsHolderAndHead(t *testing.T) {
	s := newTask(t)
	h := holder("m", 10, "a")
	after, j, err := ClaimTask(bg, s, "x", ClaimRequest{Op: OpClaim, Holder: h, Start: alive,
		Head: func(store.Task) (string, error) { return "abc", nil }})
	if err != nil || j != "" {
		t.Fatalf("err %v judgement %q", err, j)
	}
	if after.Claim == nil || after.Claim.Holder != h.Token() || after.Claim.Sha != "abc" {
		t.Fatalf("claim = %+v", after.Claim)
	}
}

func TestClaimLiveHolderRefusesClaimAndTakeOver(t *testing.T) {
	s := newTask(t)
	first, _, err := ClaimTask(bg, s, "x", ClaimRequest{Op: OpClaim, Holder: holder("m", 10, "a"), Start: alive})
	if err != nil {
		t.Fatal(err)
	}
	other := holder("m", 11, "b")
	for _, req := range []ClaimRequest{
		{Op: OpClaim, Holder: other, Start: alive},
		{Op: OpTakeOver, Holder: other, Start: alive, Expect: first.Claim.ID},
	} {
		_, _, err := ClaimTask(bg, s, "x", req)
		r := refusedWith(t, err, errcode.ClaimHeld)
		if r.Judgement != "live" || r.Holder != first.Claim.Holder {
			t.Fatalf("%s: %+v", req.Op, r)
		}
	}
}

func TestClaimDeadHolderReplacedWithPrev(t *testing.T) {
	s := newTask(t)
	first, _, _ := ClaimTask(bg, s, "x", ClaimRequest{Op: OpClaim, Holder: holder("m", 10, "a"), Start: alive})
	second, j, err := ClaimTask(bg, s, "x", ClaimRequest{Op: OpClaim, Holder: holder("m", 11, "b"), Start: gone})
	if err != nil || j != "dead" {
		t.Fatalf("err %v judgement %q", err, j)
	}
	if second.Claim.ID == first.Claim.ID || second.Claim.Holder != holder("m", 11, "b").Token() {
		t.Fatalf("claim = %+v", second.Claim)
	}
	evs, err := s.Events(bg, "x")
	if err != nil {
		t.Fatal(err)
	}
	var d store.ClaimData
	if err := json.Unmarshal(evs[len(evs)-1].Data, &d); err != nil || d.Prev != first.Claim.ID {
		t.Fatalf("prev = %q (%v), want %q", d.Prev, err, first.Claim.ID)
	}
}

func TestTakeOverUnknownHolder(t *testing.T) {
	s := newTask(t)
	first, _, _ := ClaimTask(bg, s, "x", ClaimRequest{Op: OpClaim, Holder: holder("other", 10, "a"), Start: alive})
	me := holder("m", 11, "b")
	_, _, err := ClaimTask(bg, s, "x", ClaimRequest{Op: OpClaim, Holder: me, Start: alive})
	if r := refusedWith(t, err, errcode.ClaimHeld); r.Judgement != "unknown" {
		t.Fatalf("judgement = %s", r.Judgement)
	}
	_, _, err = ClaimTask(bg, s, "x", ClaimRequest{Op: OpTakeOver, Holder: me, Start: alive, Expect: "stale"})
	_ = refusedWith(t, err, errcode.ClaimSuperseded)
	_, _, err = ClaimTask(bg, s, "x", ClaimRequest{Op: OpTakeOver, Holder: me, Start: alive})
	_ = refusedWith(t, err, errcode.ClaimSuperseded)
	after, _, err := ClaimTask(bg, s, "x", ClaimRequest{Op: OpTakeOver, Holder: me, Start: alive, Expect: first.Claim.ID})
	if err != nil || after.Claim.Holder != me.Token() {
		t.Fatalf("take-over: %v %+v", err, after.Claim)
	}
}

func TestReleaseNeedsCurrentID(t *testing.T) {
	s := newTask(t)
	first, _, _ := ClaimTask(bg, s, "x", ClaimRequest{Op: OpClaim, Holder: holder("m", 10, "a"), Start: alive})
	_, _, err := ClaimTask(bg, s, "x", ClaimRequest{Op: OpRelease, ID: "old"})
	_ = refusedWith(t, err, errcode.ClaimSuperseded)
	after, _, err := ClaimTask(bg, s, "x", ClaimRequest{Op: OpRelease, ID: first.Claim.ID})
	if err != nil || after.Claim != nil {
		t.Fatalf("release: %v %+v", err, after.Claim)
	}
}

func TestOwnClaimKeepsIDAndWritesNothing(t *testing.T) {
	for _, op := range []string{OpClaim, OpTakeOver} {
		t.Run(op, func(t *testing.T) {
			s := newTask(t)
			h := holder("m", 10, "a")
			first, _, err := ClaimTask(bg, s, "x", ClaimRequest{Op: OpClaim, Holder: h, Start: alive,
				Head: func(store.Task) (string, error) { return "abc", nil }})
			if err != nil {
				t.Fatal(err)
			}
			again, _, err := ClaimTask(bg, s, "x", ClaimRequest{Op: op, Holder: h, Start: alive, Expect: first.Claim.ID,
				Head: func(store.Task) (string, error) { return "def", nil }})
			if err != nil || again.Claim == nil || *again.Claim != *first.Claim {
				t.Fatalf("%s: err %v claim %+v, want %+v", op, err, again.Claim, first.Claim)
			}
			evs, err := s.Events(bg, "x")
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, e := range evs {
				if e.Kind == store.KindClaim {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("%s: %d claim events, want 1", op, n)
			}
		})
	}
}
