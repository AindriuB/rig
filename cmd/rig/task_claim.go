package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/AindriuB/rig/internal/claim"
	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
)

const (
	claimUsage    = "usage: rig task claim <task> [--pid <n>] [--session <id>] [--expect <claim id>] [--actor <name>] [--json] [--repo <dir>]"
	releaseUsage  = "usage: rig task claim release <task> --claim <id> [--reason <text>] [--actor <name>] [--json] [--repo <dir>]"
	takeOverUsage = "usage: rig task claim take-over <task> --expect <claim id> [--pid <n>] [--session <id>] [--reason <text>] [--actor <name>] [--json] [--repo <dir>]"

	// envClaimPID and envClaimSession hold the holder when no flag names it.
	envClaimPID     = "RIG_CLAIM_PID"
	envClaimSession = "RIG_CLAIM_SESSION"
)

// claimOut is what the claim commands print under --json.
type claimOut struct {
	Task      string       `json:"task"`
	Claim     *store.Claim `json:"claim,omitempty"`
	Released  string       `json:"released,omitempty"`
	Judgement string       `json:"judgement,omitempty"`
}

// taskClaim implements `rig task claim`, `release` and `take-over`. Exit 0:
// done. Exit 1: refused (claim-held, claim-superseded, holder-invalid) and
// nothing written. Exit 2: usage or any other error.
func (a *app) taskClaim(ctx context.Context, args []string) int {
	op, usage := task.OpClaim, claimUsage
	if len(args) > 0 {
		switch args[0] {
		case "release":
			op, usage, args = task.OpRelease, releaseUsage, args[1:]
		case "take-over":
			op, usage, args = task.OpTakeOver, takeOverUsage, args[1:]
		}
	}
	cmd := "task claim"
	if op != task.OpClaim {
		cmd += " " + op
	}
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	repo, pid, session := fs.str("--repo"), fs.str("--pid"), fs.str("--session")
	expect, claimID, reason := fs.str("--expect"), fs.str("--claim"), fs.str("--reason")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 ||
		(op == task.OpRelease && (*claimID == "" || *pid != "" || *session != "" || *expect != "")) ||
		(op == task.OpTakeOver && *expect == "") ||
		(op != task.OpRelease && *claimID != "") ||
		(op == task.OpClaim && *reason != "") {
		return a.fail(cmd, "%s", usage)
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	req := task.ClaimRequest{Op: op, Expect: *expect, ID: *claimID, Reason: *reason}
	if op != task.OpRelease {
		h, err := a.claimHolder(*pid, *session)
		if err != nil {
			if code, ok := errcode.Of(err); ok && code == errcode.HolderInvalid {
				return a.claimRefused(cmd, pos[0], code, err.Error(), nil)
			}
			return a.fail(cmd, "%v", err)
		}
		req.Holder = h
	}
	w, err := a.openWork(ctx, *repo, true)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	req.Head = func(t store.Task) (string, error) { return w.head(ctx, t) }
	after, judgement, err := task.ClaimTask(ctx, w.st, pos[0], req)
	if err != nil {
		code, ok := refusedCode(err, errcode.ClaimHeld, errcode.ClaimSuperseded)
		if !ok {
			return a.storeFail(cmd, err)
		}
		var r *task.ClaimRefusedError
		if !errors.As(err, &r) {
			return a.claimRefused(cmd, pos[0], code, err.Error(), nil)
		}
		d := map[string]any{}
		if r.Holder != "" {
			d["holder"] = r.Holder
		}
		if r.Judgement != "" {
			d["judgement"] = r.Judgement
		}
		return a.claimRefused(cmd, pos[0], code, r.Msg, d)
	}
	out := claimOut{Task: after.Slug, Judgement: judgement}
	if op == task.OpRelease {
		out.Released = *claimID
	} else {
		out.Claim = after.Claim
	}
	if *asJSON {
		return a.printJSON(out)
	}
	if op == task.OpRelease {
		_, _ = fmt.Fprintf(a.stdout, "%s  released claim %s\n", after.Slug, out.Released)
		return 0
	}
	c := after.Claim
	_, _ = fmt.Fprintf(a.stdout, "%s  claim %s\n  holder %s\n  sha %s\n  since %s\n", after.Slug, c.ID, c.Holder, c.Sha, c.Since.UTC().Format("2006-01-02T15:04:05Z"))
	if judgement != "" {
		_, _ = fmt.Fprintf(a.stdout, "  replaced a %s holder\n", judgement)
	}
	return 0
}

// refusedCode returns the code of err when it is one of codes.
func refusedCode(err error, codes ...errcode.Code) (errcode.Code, bool) {
	code, ok := errcode.Of(err)
	if !ok || !slices.Contains(codes, code) {
		return "", false
	}
	return code, true
}

// claimRefused reports a refused claim operation and returns exit 1.
func (a *app) claimRefused(cmd, slug string, code errcode.Code, msg string, details map[string]any) int {
	_, _ = fmt.Fprintf(a.stderr, "rig %s: %s: %s\n", cmd, code, msg)
	a.printErrorDoc(errBody{Code: code, Message: msg, Task: slug, Details: details})
	return 1
}

// claimHolder builds the holder from the flags, else RIG_CLAIM_PID and
// RIG_CLAIM_SESSION. A bad or dead pid is an error.
func (a *app) claimHolder(pidFlag, sessionFlag string) (claim.Holder, error) {
	if pidFlag == "" {
		pidFlag = strings.TrimSpace(a.getenv(envClaimPID))
	}
	if sessionFlag == "" {
		sessionFlag = a.getenv(envClaimSession)
	}
	if pidFlag == "" {
		return claim.Holder{}, errcode.New(errcode.HolderInvalid, errors.New("no holder: pass --pid or set "+envClaimPID))
	}
	n, err := strconv.Atoi(pidFlag)
	if err != nil {
		return claim.Holder{}, errcode.New(errcode.HolderInvalid, fmt.Errorf("pid %q is not a number", pidFlag))
	}
	home, err := a.homeDir()
	if err != nil {
		return claim.Holder{}, err
	}
	machine, err := claim.MachineID(filepath.Join(home, config.Dir))
	if err != nil {
		return claim.Holder{}, err
	}
	h, err := claim.NewHolder(machine, n, sessionFlag)
	if err != nil {
		if errors.Is(err, claim.ErrNoPID) || errors.Is(err, claim.ErrNotRunning) || errors.Is(err, claim.ErrSession) {
			return claim.Holder{}, errcode.New(errcode.HolderInvalid, err)
		}
		return claim.Holder{}, fmt.Errorf("holder: %w", err)
	}
	return h, nil
}
