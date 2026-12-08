package task

import (
	"context"
	"fmt"

	"github.com/AindriuB/rig/internal/claim"
	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/proc"
	"github.com/AindriuB/rig/internal/store"
)

// Claim operations.
const (
	OpClaim    = "claim"
	OpTakeOver = "take-over"
	OpRelease  = "release"
)

// ClaimRequest is one claim, take-over or release of a task.
type ClaimRequest struct {
	Op     string
	Holder claim.Holder // claim and take-over
	// Expect is the claim id the caller believes is current. Take-over needs
	// it; claim checks it when set.
	Expect string
	// ID is the claim to release.
	ID     string
	Reason string
	// Head returns the task's branch head, "" when the branch does not exist.
	Head func(store.Task) (string, error)
	// Start reads a process start time; nil is proc.StartTime.
	Start func(int) (uint64, bool, error)
}

// ClaimRefusedError is a claim operation the claim table or a stale id refused.
// Nothing was written.
type ClaimRefusedError struct {
	Code errcode.Code
	// Holder and Judgement describe the claim in the way; empty when none.
	Holder, Judgement string
	Msg               string
}

func (e *ClaimRefusedError) Error() string { return e.Msg }

// Unwrap gives the store's sentinel for the code.
func (e *ClaimRefusedError) Unwrap() error {
	if e.Code == errcode.ClaimHeld {
		return store.ErrClaimHeld
	}
	return store.ErrClaimSuperseded
}

// ClaimTask applies req to the task ref. The judgement and the write share one
// store Update callback, so the decision is made against the log it commits to.
// judgement is how the holder in the way looked to the asker ("" when no claim
// was current). The returned task is the one after the write.
func ClaimTask(ctx context.Context, st store.Store, ref string, req ClaimRequest) (after store.Task, judgement string, err error) {
	start := req.Start
	if start == nil {
		start = proc.StartTime
	}
	after, err = st.Update(ctx, ref, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		judgement = ""
		var data store.ClaimData
		switch req.Op {
		case OpRelease:
			if cur.Claim == nil || cur.Claim.ID != req.ID {
				return nil, notCurrent(cur, req.ID)
			}
			data = store.ClaimData{Action: store.ClaimActionRelease, ID: cur.Claim.ID, Reason: req.Reason}
		case OpClaim, OpTakeOver:
			if req.Op == OpTakeOver && req.Expect == "" {
				return nil, notCurrent(cur, "")
			}
			var curID *string
			if cur.Claim != nil {
				curID = &cur.Claim.ID
				if req.Expect != "" && req.Expect != cur.Claim.ID {
					return nil, notCurrent(cur, req.Expect)
				}
			} else if req.Expect != "" {
				return nil, notCurrent(cur, req.Expect)
			}
			j := claim.Own
			if cur.Claim != nil {
				j = claim.Judge(req.Holder, cur.Claim.Holder, start)
				judgement = j.String()
			}
			if allow, code := claim.Decide(req.Op, curID, j); !allow {
				if code == string(errcode.ClaimSuperseded) {
					return nil, notCurrent(cur, req.Expect)
				}
				return nil, &ClaimRefusedError{Code: errcode.ClaimHeld, Holder: cur.Claim.Holder, Judgement: judgement,
					Msg: fmt.Sprintf("the task is claimed by %s (%s)", cur.Claim.Holder, judgement)}
			}
			if cur.Claim != nil && j == claim.Own {
				return nil, nil // own claim: allow, no write
			}
			sha := ""
			if req.Head != nil {
				var herr error
				if sha, herr = req.Head(cur); herr != nil {
					return nil, herr
				}
			}
			action := store.ClaimActionClaim
			if req.Op == OpTakeOver {
				action = store.ClaimActionTakeOver
			}
			data = store.ClaimData{Action: action, Holder: req.Holder.Token(), Sha: sha, Reason: req.Reason}
			if curID != nil {
				data.Prev = *curID
			}
		default:
			return nil, fmt.Errorf("unknown claim operation %q", req.Op)
		}
		e, err := store.NewEvent(store.KindClaim, data)
		if err != nil {
			return nil, err
		}
		return []store.Event{e}, nil
	})
	return after, judgement, err
}

func notCurrent(cur store.Task, id string) *ClaimRefusedError {
	r := &ClaimRefusedError{Code: errcode.ClaimSuperseded}
	if cur.Claim == nil {
		r.Msg = fmt.Sprintf("claim %q is not current: the task has no claim", id)
		return r
	}
	r.Holder = cur.Claim.Holder
	r.Msg = fmt.Sprintf("claim %q is not current; the current claim is %s", id, cur.Claim.ID)
	return r
}
