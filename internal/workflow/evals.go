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
	// SpecField names the task field a record's spec must equal. A pointer
	// keeps an empty name apart from no key.
	SpecField *string `json:"specField,omitempty"`
	// CriteriaField names the task field listing the exact criterion IDs a
	// record must pass. It includes the Criteria rule.
	CriteriaField *string `json:"criteriaField,omitempty"`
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
	// Details is set when the spec or criteria check failed.
	Details *Details `json:"details,omitempty"`
}

// Gap is one stage a gate found wanting.
type Gap struct {
	Stage string `json:"stage"`
	// Sha is the stale record's commit, else the head.
	Sha     string `json:"sha"`
	Problem string `json:"problem"`
	// Details is as in StageResult.
	Details *Details `json:"details,omitempty"`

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

// Details says how a record misses the task's spec revision and criteria.
// A member is set only when its check fails.
type Details struct {
	Spec     *SpecDetails     `json:"spec,omitempty"`
	Criteria *CriteriaDetails `json:"criteria,omitempty"`
}

// SpecDetails is a failed specField check.
type SpecDetails struct {
	Field    string `json:"field"`
	Expected string `json:"expected,omitempty"`
	Recorded string `json:"recorded,omitempty"`
	// FieldFault is "unset" or "type" when the task's field cannot be used.
	FieldFault string `json:"fieldFault,omitempty"`
}

// CriteriaDetails is a failed criteriaField check. Lists are sorted by byte.
type CriteriaDetails struct {
	Field            string   `json:"field"`
	FieldFault       string   `json:"fieldFault,omitempty"`
	Missing          []string `json:"missing,omitempty"`
	Unexpected       []string `json:"unexpected,omitempty"`
	Failed           []string `json:"failed,omitempty"`
	BlankRequired    int      `json:"blankRequired,omitempty"`
	RepeatedRequired []string `json:"repeatedRequired,omitempty"`
}

const (
	faultUnset = "unset"
	faultType  = "type"
)

// failure says why record e does not pass for a task with fields, or "": the
// first older rule it breaks, then every spec and criteria fault.
func (s Stage) failure(e store.Eval, fields map[string]any) (string, *Details) {
	var faults []string
	if why := s.broken(e); why != "" {
		faults = append(faults, why)
	}
	var d Details
	if s.SpecField != nil {
		var f []string
		f, d.Spec = specFaults(*s.SpecField, fields[*s.SpecField], e.Spec)
		faults = append(faults, f...)
	}
	if s.CriteriaField != nil {
		var f []string
		f, d.Criteria = s.criteriaFaults(fields[*s.CriteriaField], e.Criteria)
		faults = append(faults, f...)
	}
	why := strings.Join(faults, ", ")
	if d == (Details{}) {
		return why, nil
	}
	return why, &d
}

// PassesAlone reports whether e passes on the record alone, without the task's
// fields. A criteriaField stage asks only that the recorded criteria pass.
func (s Stage) PassesAlone(e store.Eval) bool {
	if s.CriteriaField != nil {
		s.Criteria, s.CriteriaField = true, nil
	}
	return s.broken(e) == ""
}

// broken names the first rule on the record alone that e breaks, or "".
func (s Stage) broken(e store.Eval) string {
	if !slices.Contains(s.Pass, e.Verdict) {
		return fmt.Sprintf("verdict %s", e.Verdict)
	}
	if s.Criteria && s.CriteriaField == nil {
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

// specFaults compares the recorded revision with the field's value.
func specFaults(field string, value any, recorded string) ([]string, *SpecDetails) {
	d := SpecDetails{Field: field}
	var faults []string
	if strings.TrimSpace(recorded) == "" {
		faults = append(faults, "no spec recorded")
	} else {
		d.Recorded = recorded
	}
	want, ok := value.(string)
	switch {
	case value != nil && !ok:
		d.FieldFault = faultType
		faults = append(faults, fmt.Sprintf("field %s is not a string", field))
	case strings.TrimSpace(want) == "":
		d.FieldFault = faultUnset
		faults = append(faults, fmt.Sprintf("field %s is not set", field))
	default:
		d.Expected = want
		if d.Recorded != "" && d.Recorded != want {
			faults = append(faults, fmt.Sprintf("recorded spec %q is not field %s %q", d.Recorded, field, want))
		}
	}
	if len(faults) == 0 {
		return nil, nil
	}
	return faults, &d
}

// criteriaFaults compares the recorded criteria with the IDs in the field's
// value. Blank and repeated IDs do not stop the rest being compared.
func (s Stage) criteriaFaults(value any, recorded map[string]string) ([]string, *CriteriaDetails) {
	field := *s.CriteriaField
	d := CriteriaDetails{Field: field}
	var faults []string
	ids, ok := stringList(value)
	switch {
	case !ok:
		d.FieldFault = faultType
		faults = append(faults, fmt.Sprintf("field %s is not a list of strings", field))
	case len(ids) == 0:
		d.FieldFault = faultUnset
		faults = append(faults, fmt.Sprintf("field %s is not set", field))
	}
	required, repeated := map[string]bool{}, map[string]bool{}
	for _, id := range ids {
		switch {
		case strings.TrimSpace(id) == "":
			d.BlankRequired++
		case required[id]:
			repeated[id] = true
		default:
			required[id] = true
		}
	}
	if d.FieldFault == "" {
		for _, id := range sortedKeys(required) {
			if _, ok := recorded[id]; !ok {
				d.Missing = append(d.Missing, id)
			}
		}
		for _, id := range sortedKeys(recorded) {
			if !required[id] {
				d.Unexpected = append(d.Unexpected, id)
			}
		}
	}
	for _, id := range sortedKeys(recorded) {
		if !slices.Contains(s.Pass, recorded[id]) {
			d.Failed = append(d.Failed, id)
		}
	}
	d.RepeatedRequired = sortedKeys(repeated)
	for _, c := range []struct {
		what string
		ids  []string
	}{{"missing", d.Missing}, {"unexpected", d.Unexpected}, {"failed", d.Failed}} {
		if len(c.ids) > 0 {
			faults = append(faults, c.what+" criteria "+quoted(c.ids))
		}
	}
	if d.BlankRequired > 0 {
		faults = append(faults, fmt.Sprintf("field %s has a blank ID", field))
	}
	if len(repeated) > 0 {
		faults = append(faults, fmt.Sprintf("field %s repeats %s", field, quoted(d.RepeatedRequired)))
	}
	if len(faults) == 0 {
		return nil, nil
	}
	return faults, &d
}

// stringList reads a list field's value; no value is an empty list.
func stringList(v any) ([]string, bool) {
	switch l := v.(type) {
	case nil:
		return nil, true
	case []string:
		return l, true
	case []any:
		out := make([]string, len(l))
		for i, e := range l {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	}
	return nil, false
}

// quoted lists ids, each quoted.
func quoted(ids []string) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = fmt.Sprintf("%q", id)
	}
	return strings.Join(q, ", ")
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
		if why, d := w.Evals[name].failure(*r.Record, t.Fields); why != "" {
			r.Status, r.Reason, r.Details = EvalFail, why, d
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
			r.Evidence = append(r.Evidence, Gap{Stage: name, Sha: head, code: errcode.EvidenceFailed, Details: sr.Details,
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
func (w *Workflow) validateEvals(add addFunc, suggest suggestFunc) {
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
		if s.SpecField != nil {
			w.validateStageField(add, suggest, p+".specField", *s.SpecField, TypeString)
		}
		if s.CriteriaField != nil {
			w.validateStageField(add, suggest, p+".criteriaField", *s.CriteriaField, TypeList)
		}
	}
}

// validateStageField checks that name is a declared task field of type typ.
func (w *Workflow) validateStageField(add addFunc, suggest suggestFunc, path, name, typ string) {
	builtin := func(n string) bool { return n == "title" || n == "body" }
	f, ok := w.Fields[name]
	switch {
	case name == "":
		add(path, "is empty")
		return
	case builtin(name):
		add(path, "%q is a built-in task field; want a declared field of type %q", name, typ)
	case !ok:
		add(path, "field %q is not declared", name)
	case f.Type != typ:
		add(path, "field %q is of type %q; want %q", name, f.Type, typ)
	default:
		return
	}
	var cands []string
	for _, n := range sortedKeys(w.Fields) {
		if w.Fields[n].Type == typ && !builtin(n) {
			cands = append(cands, n)
		}
	}
	suggest(name, cands)
}
