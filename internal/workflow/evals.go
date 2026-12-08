package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
)

// Stage declares one evaluation stage: who may record it, with which
// verdicts, and which records pass.
type Stage struct {
	Actors   []EvalActor `json:"actors"`
	Verdicts []string    `json:"verdicts"`
	Pass     []string    `json:"pass"`
	// Fenced stages are recorded only with the task's current claim, when it
	// has one. The recording command enforces it.
	Fenced bool `json:"fenced,omitempty"`
	// Criteria makes a record pass only with one or more criteria, each
	// with a verdict in Pass.
	Criteria  bool     `json:"criteria,omitempty"`
	FailSkips []string `json:"failSkips,omitempty"`
}

// EvalActor is an actor allowed to record a stage. With Evidence set, it is
// allowed only when one evidence ref starts with that prefix. In the file it
// is a name or {"name": n, "evidence": p}.
type EvalActor struct {
	Name     string `json:"name"`
	Evidence string `json:"evidence,omitempty"`

	object bool
}

// UnmarshalJSON reads a name or an object.
func (a *EvalActor) UnmarshalJSON(data []byte) error {
	var name string
	if err := json.Unmarshal(data, &name); err == nil {
		*a = EvalActor{Name: name}
		return nil
	}
	type plain EvalActor
	var p plain
	if err := strict(data, &p); err != nil {
		return errors.New("want a name or {\"name\": n, \"evidence\": p}")
	}
	*a = EvalActor(p)
	a.object = true
	return nil
}

// MarshalJSON writes an actor in the form it was read.
func (a EvalActor) MarshalJSON() ([]byte, error) {
	if !a.object && a.Evidence == "" {
		return json.Marshal(a.Name)
	}
	type plain EvalActor
	return json.Marshal(plain(a))
}

// Stage statuses in a StageResult.
const (
	EvalPass    = "pass"
	EvalFail    = "fail"
	EvalStale   = "stale"
	EvalMissing = "missing"
)

// StageResult is where one declared stage stands at a head.
type StageResult struct {
	Stage  string `json:"stage"`
	Status string `json:"status"`
	// Record is the record that decides: the newest at the head for pass and
	// fail, the stage's newest at another commit for stale, nil for missing.
	Record *store.Eval `json:"record,omitempty"`
	// Superseded counts the older records at the head.
	Superseded int `json:"superseded,omitempty"`
	// Reason says why a fail failed.
	Reason string `json:"reason,omitempty"`
}

// Gap is one stage a gate found wanting.
type Gap struct {
	Stage string `json:"stage"`
	// Sha is the stale record's commit, else the head.
	Sha     string `json:"sha"`
	Problem string `json:"problem"`

	code errcode.Code
}

// EvalStage returns the declared stage name.
func (w *Workflow) EvalStage(name string) (Stage, bool) {
	s, ok := w.Evals[name]
	return s, ok
}

// EvalAllowed returns nil when actor may record verdict for stage with the
// given evidence refs, else an error saying which part is refused.
func (w *Workflow) EvalAllowed(stage, actor, verdict string, evidence []string) error {
	s, ok := w.Evals[stage]
	if !ok {
		return fmt.Errorf("stage %q is not declared", stage)
	}
	listed, bound := false, ""
	for _, a := range s.Actors {
		if a.Name != actor {
			continue
		}
		listed = true
		if a.Evidence == "" || slices.ContainsFunc(evidence, func(e string) bool { return strings.HasPrefix(e, a.Evidence) }) {
			bound = ""
			break
		}
		bound = a.Evidence
	}
	switch {
	case !listed:
		return fmt.Errorf("actor %q may not record stage %q", actor, stage)
	case bound != "":
		return fmt.Errorf("actor %q records stage %q only with evidence starting %q", actor, stage, bound)
	case !slices.Contains(s.Verdicts, verdict):
		return fmt.Errorf("verdict %q is not one of stage %q's verdicts: %s", verdict, stage, strings.Join(s.Verdicts, ", "))
	}
	return nil
}

// Passes reports whether record e passes stage: its verdict is in pass, the
// criteria rule holds, no flake lacks a disposition and no skip reason is in
// failSkips. An undeclared stage passes nothing.
func (w *Workflow) Passes(stage string, e store.Eval) bool {
	s, ok := w.Evals[stage]
	return ok && s.failure(e) == ""
}

// failure names the first rule e breaks, or "".
func (s Stage) failure(e store.Eval) string {
	if !slices.Contains(s.Pass, e.Verdict) {
		return fmt.Sprintf("verdict %s", e.Verdict)
	}
	if s.Criteria {
		if len(e.Criteria) == 0 {
			return "no criteria recorded"
		}
		for _, name := range sortedKeys(e.Criteria) {
			if v := e.Criteria[name]; !slices.Contains(s.Pass, v) {
				return fmt.Sprintf("criterion %s is %s", name, v)
			}
		}
	}
	for _, f := range e.Flakes {
		if strings.TrimSpace(f.Disposition) == "" {
			return fmt.Sprintf("flake %s has no disposition", f.Test)
		}
	}
	for _, sk := range e.Skips {
		if slices.Contains(s.FailSkips, sk.Reason) {
			return fmt.Sprintf("skip reason %s", sk.Reason)
		}
	}
	return ""
}

// EvalsAt reports every declared stage, by name, at head. The newest record
// at head decides; older records at head are superseded and stay in t.Evals.
func (w *Workflow) EvalsAt(t store.Task, head string) []StageResult {
	out := make([]StageResult, 0, len(w.Evals))
	for _, name := range sortedKeys(w.Evals) {
		out = append(out, w.stageAt(name, t, head))
	}
	return out
}

func (w *Workflow) stageAt(name string, t store.Task, head string) StageResult {
	r := StageResult{Stage: name, Status: EvalMissing}
	var newest *store.Eval
	for i := range t.Evals {
		e := &t.Evals[i]
		if e.Stage != name {
			continue
		}
		newest = e
		if e.Sha == head {
			if r.Record != nil && r.Record.Sha == head {
				r.Superseded++
			}
			r.Record = e
		}
	}
	switch {
	case newest == nil:
	case r.Record == nil:
		r.Status, r.Record = EvalStale, newest
	default:
		if why := w.Evals[name].failure(*r.Record); why != "" {
			r.Status, r.Reason = EvalFail, why
		} else {
			r.Status = EvalPass
		}
	}
	return r
}

// checkEvals evaluates an evals gate.
func (w *Workflow) checkEvals(ctx context.Context, env Env, t store.Task, tr Transition, args Args, g Gate) GateResult {
	r := GateResult{Gate: g.Kind}
	fail := func(code errcode.Code, format string, v ...any) GateResult {
		r.Code, r.Message = code, fmt.Sprintf(format, v...)
		return r
	}
	if env.HeadSha == nil {
		return fail(errcode.HeadMoved, "the branch head is not available")
	}
	head, err := env.HeadSha(ctx, t)
	switch {
	case err != nil:
		return fail(errcode.HeadMoved, "read the branch head: %v", err)
	case head == "":
		return fail(errcode.HeadMoved, "the task's branch does not exist")
	case tr.Takes == TakesSha && args.Sha != head:
		return fail(errcode.HeadMoved, "sha %q is not the branch head %s", args.Sha, head)
	}
	for _, name := range g.Stages {
		sr := w.stageAt(name, t, head)
		switch sr.Status {
		case EvalMissing:
			r.Evidence = append(r.Evidence, Gap{Stage: name, Sha: head, code: errcode.EvidenceMissing,
				Problem: fmt.Sprintf("no record at any commit; head is %s", head)})
		case EvalStale:
			r.Evidence = append(r.Evidence, Gap{Stage: name, Sha: sr.Record.Sha, code: errcode.EvidenceStale,
				Problem: fmt.Sprintf("newest record is at %s; head is %s", sr.Record.Sha, head)})
		case EvalFail:
			r.Evidence = append(r.Evidence, Gap{Stage: name, Sha: head, code: errcode.EvidenceFailed,
				Problem: fmt.Sprintf("record at head %s fails: %s", head, sr.Reason)})
		}
	}
	if len(r.Evidence) == 0 {
		r.OK = true
		return r
	}
	var parts []string
	for _, c := range []errcode.Code{errcode.EvidenceMissing, errcode.EvidenceStale, errcode.EvidenceFailed} {
		for _, gap := range r.Evidence {
			if gap.code == c {
				if r.Code == "" {
					r.Code = c
				}
				parts = append(parts, fmt.Sprintf("%s: %s", gap.Stage, gap.Problem))
			}
		}
	}
	r.Message = strings.Join(parts, "; ")
	return r
}

// checkClaim evaluates a claim gate; the implicit check shares it.
func checkClaim(gate string, t store.Task, args Args) GateResult {
	r := GateResult{Gate: gate, OK: true}
	current := ""
	if t.Claim != nil {
		current = t.Claim.ID
	}
	switch err := store.CheckClaimID(current, args.Claim); {
	case errors.Is(err, store.ErrClaimHeld):
		r.OK, r.Code = false, errcode.ClaimHeld
		r.Message = fmt.Sprintf("the task is claimed by %s (claim %s); no claim given", t.Claim.Holder, t.Claim.ID)
	case errors.Is(err, store.ErrClaimSuperseded) && t.Claim == nil:
		r.OK, r.Code = false, errcode.ClaimSuperseded
		r.Message = fmt.Sprintf("claim %s is not current: the task has no claim", args.Claim)
	case errors.Is(err, store.ErrClaimSuperseded):
		r.OK, r.Code = false, errcode.ClaimSuperseded
		r.Message = fmt.Sprintf("claim %s is not current; the current claim is %s", args.Claim, t.Claim.ID)
	}
	return r
}

// validateEvals checks the stage table.
func (w *Workflow) validateEvals(add func(path, format string, v ...any)) {
	for _, name := range sortedKeys(w.Evals) {
		s := w.Evals[name]
		p := "evals." + name
		if name == "" {
			add("evals", "a stage name is empty")
		}
		if len(s.Actors) == 0 {
			add(p+".actors", "is empty; name at least one actor")
		}
		for i, a := range s.Actors {
			ap := fmt.Sprintf("%s.actors[%d]", p, i)
			if a.Name == "" {
				add(ap, "actor name is empty")
			}
			if a.object && a.Evidence == "" {
				add(ap+".evidence", "is empty")
			}
		}
		if len(s.Verdicts) == 0 {
			add(p+".verdicts", "is empty; name at least one verdict")
		}
		for i, v := range s.Verdicts {
			if v == "" {
				add(fmt.Sprintf("%s.verdicts[%d]", p, i), "is empty")
			}
		}
		if len(s.Pass) == 0 {
			add(p+".pass", "is empty; name at least one passing verdict")
		}
		for i, v := range s.Pass {
			if !slices.Contains(s.Verdicts, v) {
				add(fmt.Sprintf("%s.pass[%d]", p, i), "verdict %q is not in verdicts", v)
			}
		}
		for i, r := range s.FailSkips {
			if r == "" {
				add(fmt.Sprintf("%s.failSkips[%d]", p, i), "is empty")
			}
		}
	}
}
