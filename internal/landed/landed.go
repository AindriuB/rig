// Package landed answers whether a task's commit reached the default branch.
// It knows the ancestor proof (offline) and the forge proof (online, which
// also covers squash and rebase merges). Whether the task is in a merged
// state is the caller's condition, not this package's.
package landed

import (
	"context"
	"errors"
	"strconv"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/git"
)

// The proofs a Result can carry.
const (
	ProofAncestor = "ancestor"
	ProofForge    = "forge"
)

// Input names the commit to check.
type Input struct {
	DefaultBranch string // required
	Branch        string // the task's head branch
	Tip           string // the task branch's tip SHA
	PR            int    // the recorded PR number; 0 if none
	// Forge enables the forge proof; nil means offline.
	Forge forge.Forge
}

// Result is the outcome of Check. Proof is "" when Landed is false.
type Result struct {
	Landed bool
	Proof  string
}

// Check tries the ancestor proof, then the forge proof if a forge was given.
// Not landed is a nil error; a forge failure is an error, never "not landed".
func Check(ctx context.Context, repo git.Repo, in Input) (Result, error) {
	if in.DefaultBranch == "" {
		return Result{}, errors.New("landed: default branch is unknown")
	}
	ok, err := ancestor(ctx, repo, in)
	if err != nil {
		return Result{}, err
	}
	if ok {
		return Result{Landed: true, Proof: ProofAncestor}, nil
	}
	if in.Forge == nil {
		return Result{}, nil
	}
	ok, err = viaForge(ctx, in)
	if err != nil {
		return Result{}, err
	}
	if ok {
		return Result{Landed: true, Proof: ProofForge}, nil
	}
	return Result{}, nil
}

func ancestor(ctx context.Context, repo git.Repo, in Input) (bool, error) {
	ref := "refs/remotes/origin/" + in.DefaultBranch
	_, ok, err := repo.ResolveRef(ctx, ref)
	if err != nil || !ok {
		return false, err
	}
	if in.Tip == "" {
		return false, nil
	}
	// A tip absent from the local object db cannot be an ancestor; let the forge proof decide.
	if _, ok, err := repo.ResolveRef(ctx, in.Tip+"^{commit}"); err != nil || !ok {
		return false, err
	}
	return repo.IsAncestor(ctx, in.Tip, ref)
}

func viaForge(ctx context.Context, in Input) (bool, error) {
	if in.PR > 0 {
		pr, err := in.Forge.ViewPR(ctx, strconv.Itoa(in.PR))
		if err != nil && !errors.Is(err, forge.ErrNotFound) {
			return false, err
		}
		if err == nil && proves(pr, in) {
			return true, nil
		}
	}
	prs, err := in.Forge.ListPRs(ctx, forge.ListOptions{State: forge.StateMerged, Head: in.Branch})
	if err != nil {
		return false, err
	}
	for _, pr := range prs {
		if proves(pr, in) {
			return true, nil
		}
	}
	return false, nil
}

func proves(pr forge.PullRequest, in Input) bool {
	return pr.State == forge.StateMerged && pr.Base == in.DefaultBranch &&
		pr.Head == in.Branch && pr.HeadSHA == in.Tip && in.Tip != ""
}
