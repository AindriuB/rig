// Package forgetest is an in-memory forge for tests. It records every call and
// returns what the test set up.
package forgetest

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"github.com/AindriuB/rig/internal/forge"
)

// Forge is a forge.Forge backed by a slice of pull requests.
type Forge struct {
	mu sync.Mutex

	PRs []forge.PullRequest
	// Wait and WaitErr are what WaitChecks returns. WaitBlock makes it
	// block until its context ends instead. WaitSeq holds the errors the
	// first calls return, one each, before Wait and WaitErr apply.
	WaitSeq   []error
	Wait      forge.WaitResult
	WaitErr   error
	WaitBlock bool
	// Logs and LogsErr are what FailedLogs returns.
	Logs    []forge.LogLine
	LogsErr error
	// CommitRuns and RunsErr are what Runs returns.
	CommitRuns []forge.Run
	RunsErr    error
	// Err, when set, is returned by every other method.
	Err error

	// Calls lists the methods called, in order, as "Method arg".
	Calls   []string
	Created []forge.CreatePRInput
}

var _ forge.Forge = (*Forge)(nil)

func (f *Forge) record(format string, a ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, fmt.Sprintf(format, a...))
}

// ViewPR finds a pull request by number, URL or head branch.
func (f *Forge) ViewPR(_ context.Context, ref string) (forge.PullRequest, error) {
	f.record("ViewPR %s", ref)
	if f.Err != nil {
		return forge.PullRequest{}, f.Err
	}
	for _, pr := range f.PRs {
		if strconv.Itoa(pr.Number) == ref || pr.URL == ref || pr.Head == ref {
			return pr, nil
		}
	}
	return forge.PullRequest{}, forge.ErrNotFound
}

// ListPRs lists the fake's pull requests.
func (f *Forge) ListPRs(_ context.Context, opts forge.ListOptions) ([]forge.PullRequest, error) {
	f.record("ListPRs %+v", opts)
	if f.Err != nil {
		return nil, f.Err
	}
	state := opts.State
	if state == "" {
		state = forge.StateOpen
	}
	var out []forge.PullRequest
	for _, pr := range f.PRs {
		if pr.State != state || (opts.Head != "" && pr.Head != opts.Head) {
			continue
		}
		if opts.Limit > 0 && len(out) == opts.Limit {
			break
		}
		out = append(out, pr)
	}
	return out, nil
}

// CreatePR opens a pull request on the fake.
func (f *Forge) CreatePR(_ context.Context, in forge.CreatePRInput) (forge.PullRequest, error) {
	f.record("CreatePR %s", in.Head)
	if f.Err != nil {
		return forge.PullRequest{}, f.Err
	}
	if in.Head == "" {
		return forge.PullRequest{}, fmt.Errorf("fake: CreatePR needs a head branch")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.PRs) + 1
	pr := forge.PullRequest{
		Number: n, URL: fmt.Sprintf("https://forge.example/pr/%d", n),
		Title: in.Title, State: forge.StateOpen, Draft: in.Draft,
		Head: in.Head, Base: in.Base, Mergeable: forge.MergeableUnknown,
	}
	f.PRs = append(f.PRs, pr)
	f.Created = append(f.Created, in)
	return pr, nil
}

// Checks returns the fake's checks for a pull request.
func (f *Forge) Checks(_ context.Context, pr int) ([]forge.Check, error) {
	f.record("Checks %d", pr)
	if f.Err != nil {
		return nil, f.Err
	}
	for _, p := range f.PRs {
		if p.Number == pr {
			return p.Checks, nil
		}
	}
	return nil, forge.ErrNotFound
}

// WaitChecks returns the fake's wait result.
func (f *Forge) WaitChecks(ctx context.Context, t forge.WaitTarget) (forge.WaitResult, error) {
	f.record("WaitChecks %+v", t)
	if f.WaitBlock {
		<-ctx.Done()
		return forge.WaitResult{}, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.WaitSeq) > 0 {
		err := f.WaitSeq[0]
		f.WaitSeq = f.WaitSeq[1:]
		return forge.WaitResult{}, err
	}
	return f.Wait, f.WaitErr
}

// FailedLogs returns the fake's failed-check logs.
func (f *Forge) FailedLogs(_ context.Context, t forge.WaitTarget, _ []forge.Check) ([]forge.LogLine, error) {
	f.record("FailedLogs %+v", t)
	return f.Logs, f.LogsErr
}

// Runs returns the fake's runs on a commit.
func (f *Forge) Runs(_ context.Context, sha, workflow string) ([]forge.Run, error) {
	f.record("Runs %s %s", sha, workflow)
	return f.CommitRuns, f.RunsErr
}
