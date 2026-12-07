// Package head decides whether a result recorded at a commit still speaks for
// the head of a task's branch. Only this package holds the rule.
package head

import (
	"context"
)

// Reasons a result is stale.
const (
	NoHead  = "no-head"
	Missing = "missing"
	Older   = "older"
)

// Status is whether a result at one commit is stale against the head.
type Status struct {
	Stale  bool   `json:"stale"`
	Reason string `json:"staleReason,omitempty"`
}

// Judge compares sha to branchHead. present says whether sha is a commit in
// the object store.
func Judge(sha, branchHead string, present bool) Status {
	switch {
	case sha == branchHead:
		return Status{}
	case branchHead == "":
		return Status{Stale: true, Reason: NoHead}
	case !present:
		return Status{Stale: true, Reason: Missing}
	}
	return Status{Stale: true, Reason: Older}
}

// Commits is the part of the git repository Resolve needs.
type Commits interface {
	HasCommit(ctx context.Context, sha string) (bool, error)
}

// Resolve is Judge that asks repo whether sha is present, and only when the
// answer can change the result.
func Resolve(ctx context.Context, repo Commits, sha, branchHead string) (Status, error) {
	if sha == branchHead || branchHead == "" {
		return Judge(sha, branchHead, false), nil
	}
	ok, err := repo.HasCommit(ctx, sha)
	if err != nil {
		return Status{}, err
	}
	return Judge(sha, branchHead, ok), nil
}
