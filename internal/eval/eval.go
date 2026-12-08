// Package eval records evaluator verdicts on a task and lists them with their
// staleness. The workflow decides who may record what; the store fences the
// write with the task's claim.
package eval

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/head"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
	"github.com/AindriuB/rig/internal/workflow"
)

// RefusedError is a record the workflow, the commit or the claim refused.
// Nothing was written.
type RefusedError struct {
	Code errcode.Code
	Msg  string
}

func (e *RefusedError) Error() string { return e.Msg }

// Commits is the part of the repository Add needs.
type Commits = head.Commits

// Add records d for the task ref as actor. d.ID, Short and Repo are filled
// here. The checks that read the task and the write share one store Update.
func Add(ctx context.Context, st store.Store, wf *workflow.Workflow, repo Commits, ref, actor string, d store.EvalData) (store.Eval, error) {
	if err := wf.EvalAllowed(d.Stage, actor, d.Verdict, d.Evidence); err != nil {
		return store.Eval{}, &RefusedError{Code: errcode.EvalRefused, Msg: err.Error()}
	}
	if !task.FullCommitID(d.Sha) {
		return store.Eval{}, &RefusedError{Code: errcode.ShaUnknown, Msg: fmt.Sprintf("--sha must be the full commit id (40 or 64 lowercase hex characters), not %s", d.Sha)}
	}
	ok, err := repo.HasCommit(ctx, d.Sha)
	if err != nil {
		return store.Eval{}, err
	}
	if !ok {
		return store.Eval{}, &RefusedError{Code: errcode.ShaUnknown, Msg: fmt.Sprintf("--sha %s is not a commit in this repository", d.Sha)}
	}
	stage, _ := wf.EvalStage(d.Stage)
	d.ID = store.NewULID(time.Now())
	after, err := st.Update(ctx, ref, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		current := ""
		if cur.Claim != nil {
			current = cur.Claim.ID
		}
		switch err := store.CheckClaimID(current, d.Claim); {
		case errors.Is(err, store.ErrClaimSuperseded):
			return nil, &RefusedError{Code: errcode.ClaimSuperseded, Msg: fmt.Sprintf("claim %s is not the task's current claim", d.Claim)}
		case errors.Is(err, store.ErrClaimHeld) && stage.Fenced:
			return nil, &RefusedError{Code: errcode.ClaimHeld, Msg: fmt.Sprintf("stage %s is fenced and the task is claimed: pass --claim %s", d.Stage, cur.Claim.ID)}
		}
		ev, err := store.NewEvent(store.KindEval, d)
		return []store.Event{ev}, err
	})
	if err != nil {
		var r *RefusedError
		switch {
		case errors.As(err, &r):
		case errors.Is(err, store.ErrClaimSuperseded):
			err = &RefusedError{Code: errcode.ClaimSuperseded, Msg: err.Error()}
		case errors.Is(err, store.ErrClaimHeld):
			err = &RefusedError{Code: errcode.ClaimHeld, Msg: err.Error()}
		}
		return store.Eval{}, err
	}
	for _, e := range after.Evals {
		if e.ID == d.ID {
			return e, nil
		}
	}
	return store.Eval{}, errors.New("the new eval is missing from the store")
}

// RepoOf is origin's repo key, or "" when there is no origin or it has none.
func RepoOf(ctx context.Context, r git.Repo) string {
	u, err := r.RemoteURL(ctx, "origin")
	if err != nil {
		return ""
	}
	k, err := config.RepoKey(u)
	if err != nil {
		return ""
	}
	return k
}

// Row is one listed record.
type Row struct {
	store.Eval
	// Superseded says a newer record of the stage at the same sha exists.
	Superseded  bool   `json:"superseded"`
	Stale       bool   `json:"stale"`
	StaleReason string `json:"staleReason,omitempty"`
}

// List returns t's records in log order, of one stage when stage is not "",
// each judged against branchHead.
func List(ctx context.Context, repo Commits, t store.Task, branchHead, stage string) ([]Row, error) {
	rows := []Row{}
	for i, e := range t.Evals {
		if stage != "" && e.Stage != stage {
			continue
		}
		r := Row{Eval: e}
		for _, later := range t.Evals[i+1:] {
			if later.Stage == e.Stage && later.Sha == e.Sha {
				r.Superseded = true
				break
			}
		}
		st, err := head.Resolve(ctx, repo, e.Sha, branchHead)
		if err != nil {
			return nil, err
		}
		r.Stale, r.StaleReason = st.Stale, st.Reason
		rows = append(rows, r)
	}
	return rows, nil
}
