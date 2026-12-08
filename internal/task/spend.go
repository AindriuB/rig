package task

import (
	"context"
	"errors"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

// SpendRequest is one spend of a counter by one.
type SpendRequest struct {
	Counter string
	Reason  string
	// Claim is the claim id the caller holds; empty when it holds none.
	Claim string
}

// SpendTask counts req.Counter by one on the task ref. The claim check, the
// cap check and the write share one store Update, so two spends at the last
// unit cannot both pass. A cap error carries errcode.CapReached; a claim
// refusal is a *ClaimRefusedError. Nothing is written on an error.
func SpendTask(ctx context.Context, st store.Store, wf *workflow.Workflow, ref string, req SpendRequest) (store.Task, error) {
	return st.Update(ctx, ref, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		current := ""
		if cur.Claim != nil {
			current = cur.Claim.ID
		}
		switch err := store.CheckClaimID(current, req.Claim); {
		case errors.Is(err, store.ErrClaimHeld):
			return nil, &ClaimRefusedError{Code: errcode.ClaimHeld, Holder: cur.Claim.Holder,
				Msg: "the task is claimed: spend with the --claim id you hold"}
		case errors.Is(err, store.ErrClaimSuperseded):
			return nil, notCurrent(cur, req.Claim)
		}
		if err := wf.SpendAllowed(cur, req.Counter); err != nil {
			return nil, err
		}
		e, err := store.NewEvent(store.KindCount, store.CountData{Counter: req.Counter, By: 1, Reason: req.Reason, Claim: req.Claim})
		if err != nil {
			return nil, err
		}
		return []store.Event{e}, nil
	})
}
