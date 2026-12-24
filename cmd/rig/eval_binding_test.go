package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	ebSpec     = "specField"
	ebCriteria = "criteriaField"
)

// ebFlow writes the fixture, with its stage changed by edit, to a new file.
func ebFlow(t *testing.T, edit func(stage map[string]any)) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "eval-binding.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wf map[string]any
	if err := json.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(wf["evals"].(map[string]any)["acceptance"].(map[string]any))
	}
	if data, err = json.MarshalIndent(wf, "", "  "); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "eb.json")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// ebEnv is task x at commit e.tip with specRev A and AC1 and AC2 required.
func ebEnv(t *testing.T, edit func(map[string]any)) *cleanEnv {
	t.Helper()
	e := newCleanEnv(t, ebFlow(t, edit), false, false)
	ebSet(t, e, "specRev=A", `requiredCriteria=["AC1","AC2"]`)
	return e
}

func ebSet(t *testing.T, e *cleanEnv, fields ...string) {
	t.Helper()
	args := []string{"task", "set", "x"}
	for _, f := range fields {
		args = append(args, "--field", f)
	}
	e.mustRig(t, args...)
}

// ebRecord records a passing verdict at sha for revision spec ("" records
// none) with the given id=verdict criteria and any extra flags.
func ebRecord(t *testing.T, e *cleanEnv, sha, spec string, criteria []string, extra ...string) {
	t.Helper()
	args := []string{"eval", "add", "x", "--stage", "acceptance", "--verdict", "pass", "--sha", sha}
	if spec != "" {
		args = append(args, "--spec", spec)
	}
	for _, c := range criteria {
		args = append(args, "--criterion", c)
	}
	if r := e.as(t, "acceptance", append(args, extra...)...); r.code != 0 {
		t.Fatalf("eval add: %+v", r)
	}
}

var ebBoth = []string{"AC1=pass", "AC2=pass"}

func ebRecords(t *testing.T, e *cleanEnv) int {
	t.Helper()
	var rows []map[string]any
	r := e.mustRig(t, "eval", "list", "x", "--json")
	if err := json.Unmarshal([]byte(r.out), &rows); err != nil {
		t.Fatalf("eval list: %v: %+v", err, r)
	}
	return len(rows)
}

func ebTransitions(t *testing.T, e *cleanEnv) int {
	t.Helper()
	r := e.mustRig(t, "task", "log", "x", "--json")
	return strings.Count(r.out, `"kind": "transition"`)
}

func ebWantState(t *testing.T, e *cleanEnv, state string) {
	t.Helper()
	s, _ := e.mustSit(t)["state"].(map[string]any)
	if s["recorded"] != state || s["effective"] != state {
		t.Errorf("state = %v, want %s", s, state)
	}
}

// ebWant is how a stage should stand: its status and, when it fails, the
// reason and the details as JSON.
type ebWant struct{ status, reason, details string }

var ebPass = ebWant{status: "pass"}

func ebFail(reason, details string) ebWant { return ebWant{"fail", reason, details} }

func ebJSON(t *testing.T, s string) any {
	t.Helper()
	if s == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return v
}

func ebStage(t *testing.T, e *cleanEnv, want ebWant) {
	t.Helper()
	got := evalByStage(t, e.mustSit(t), "acceptance")
	reason, _ := got["reason"].(string)
	if got["status"] != want.status || reason != want.reason {
		t.Errorf("situation: status %v reason %q, want %s %q", got["status"], reason, want.status, want.reason)
	}
	if _, has := got["details"]; has != (want.details != "") || !reflect.DeepEqual(got["details"], ebJSON(t, want.details)) {
		t.Errorf("situation: details = %v, want %s", got["details"], want.details)
	}
}

// ebMove checks the stage in the situation and then moves the task to state,
// taking sha when given. A pass moves it; anything else is refused and leaves
// the state and the records as they were.
func ebMove(t *testing.T, e *cleanEnv, state, sha string, want ebWant) {
	t.Helper()
	ebStage(t, e, want)
	before, _ := e.mustSit(t)["state"].(map[string]any)
	records, moves := ebRecords(t, e), ebTransitions(t, e)
	args := []string{"task", "move", "x", state, "--json"}
	if sha != "" {
		args = append(args, "--sha", sha)
	}
	r := e.as(t, "orchestrator", args...)
	if want.status == "pass" {
		if r.code != 0 {
			t.Fatalf("move to %s: %+v", state, r)
		}
		ebWantState(t, e, state)
		return
	}
	if r.code != 1 {
		t.Fatalf("move to %s: exit %d, want 1: %+v", state, r.code, r)
	}
	code, problem := "evidence-failed", ""
	head := gitc(t, e.wt, "rev-parse", "HEAD")
	if want.status == "stale" {
		code = "evidence-stale"
	} else {
		problem = fmt.Sprintf("record at head %s fails: %s", head, want.reason)
	}
	var gate map[string]any
	gates, _ := evalErr(t, r)["gates"].([]any)
	for _, g := range gates {
		if m, _ := g.(map[string]any); m["gate"] == "evals" {
			gate = m
		}
	}
	evidence, _ := gate["evidence"].([]any)
	if gate["code"] != code || len(evidence) != 1 {
		t.Fatalf("gate = %v, want %s with one entry", gate, code)
	}
	gap, _ := evidence[0].(map[string]any)
	if gap["stage"] != "acceptance" || (problem != "" && gap["problem"] != problem) {
		t.Errorf("evidence = %v, want problem %q", gap, problem)
	}
	if _, has := gap["details"]; has != (want.details != "") || !reflect.DeepEqual(gap["details"], ebJSON(t, want.details)) {
		t.Errorf("evidence details = %v, want %s", gap["details"], want.details)
	}
	after, _ := e.mustSit(t)["state"].(map[string]any)
	if !reflect.DeepEqual(before, after) || ebTransitions(t, e) != moves {
		t.Errorf("a refusal changed the state: %v then %v", before, after)
	}
	if n := ebRecords(t, e); n != records {
		t.Errorf("records = %d, want %d", n, records)
	}
}

const (
	ebSpecDiffers    = `recorded spec "A" is not field specRev "B"`
	ebSpecDiffersDoc = `{"spec":{"field":"specRev","expected":"B","recorded":"A"}}`
	ebNoAC2          = `missing criteria "AC2"`
	ebNoAC2Doc       = `{"criteria":{"field":"requiredCriteria","missing":["AC2"]}}`
	ebNoAC3          = `missing criteria "AC3"`
	ebNoAC3Doc       = `{"criteria":{"field":"requiredCriteria","missing":["AC3"]}}`
)

func TestEvalBindingMatrix(t *testing.T) {
	// each starts a case with a passing record for A with both IDs.
	each := func(name string, f func(*testing.T, *cleanEnv)) {
		t.Run(name, func(t *testing.T) {
			e := ebEnv(t, nil)
			ebRecord(t, e, e.tip, "A", ebBoth)
			f(t, e)
		})
	}
	// only starts a case with the single record given.
	only := func(name string, criteria []string, want ebWant) {
		t.Run(name, func(t *testing.T) {
			e := ebEnv(t, nil)
			ebRecord(t, e, e.tip, "A", criteria)
			ebMove(t, e, "verified", e.tip, want)
		})
	}
	each("row_1", func(t *testing.T, e *cleanEnv) {
		t.Helper()
		ebSet(t, e, `requiredCriteria=["AC2","AC1"]`)
		ebMove(t, e, "verified", e.tip, ebPass)
	})
	each("row_2", func(t *testing.T, e *cleanEnv) {
		t.Helper()
		ebSet(t, e, "specRev=B")
		ebMove(t, e, "verified", e.tip, ebFail(ebSpecDiffers, ebSpecDiffersDoc))
	})
	each("row_3", func(t *testing.T, e *cleanEnv) {
		t.Helper()
		ebSet(t, e, "specRev=B")
		ebRecord(t, e, e.tip, "B", ebBoth)
		ebMove(t, e, "verified", e.tip, ebPass)
	})
	each("row_4_recorded", func(t *testing.T, e *cleanEnv) {
		t.Helper()
		ebRecord(t, e, e.tip, "", ebBoth)
		ebMove(t, e, "verified", e.tip, ebFail("no spec recorded", `{"spec":{"field":"specRev","expected":"A"}}`))
	})
	each("row_4_expected", func(t *testing.T, e *cleanEnv) {
		t.Helper()
		ebSet(t, e, "specRev=")
		ebMove(t, e, "verified", e.tip, ebFail("field specRev is not set",
			`{"spec":{"field":"specRev","recorded":"A","fieldFault":"unset"}}`))
	})
	only("row_5", []string{"AC1=pass"}, ebFail(ebNoAC2, ebNoAC2Doc))
	only("row_6", []string{"AC1=pass", "AC3=pass"}, ebFail(`missing criteria "AC2", unexpected criteria "AC3"`,
		`{"criteria":{"field":"requiredCriteria","missing":["AC2"],"unexpected":["AC3"]}}`))
	each("row_7", func(t *testing.T, e *cleanEnv) {
		t.Helper()
		ebSet(t, e, `requiredCriteria=["AC1","AC2","AC3"]`)
		ebMove(t, e, "verified", e.tip, ebFail(ebNoAC3, ebNoAC3Doc))
		ebRecord(t, e, e.tip, "A", []string{"AC1=pass", "AC2=pass", "AC3=pass"})
		ebMove(t, e, "verified", e.tip, ebPass)
	})
	only("row_8", []string{"AC1=pass", "AC2=fail"}, ebFail(`failed criteria "AC2"`,
		`{"criteria":{"field":"requiredCriteria","failed":["AC2"]}}`))
	each("row_9", func(t *testing.T, e *cleanEnv) {
		t.Helper()
		ebRecord(t, e, e.tip, "A", []string{"AC1=pass"})
		ebMove(t, e, "verified", e.tip, ebFail(ebNoAC2, ebNoAC2Doc))
	})
	each("row_10", func(t *testing.T, e *cleanEnv) {
		t.Helper()
		gitc(t, e.wt, "commit", "-q", "--allow-empty", "-m", "more")
		ebMove(t, e, "verified", gitc(t, e.wt, "rev-parse", "HEAD"), ebWant{status: "stale"})
	})
}

func TestEvalBindingCorrected(t *testing.T) {
	// fixed refuses the move, records a correct pass and moves.
	fixed := func(t *testing.T, e *cleanEnv, spec string, want ebWant) {
		t.Helper()
		ebMove(t, e, "verified", e.tip, want)
		ebRecord(t, e, e.tip, spec, ebBoth)
		ebMove(t, e, "verified", e.tip, ebPass)
	}
	t.Run("row_2", func(t *testing.T) {
		e := ebEnv(t, nil)
		ebRecord(t, e, e.tip, "A", ebBoth)
		ebSet(t, e, "specRev=B")
		fixed(t, e, "B", ebFail(ebSpecDiffers, ebSpecDiffersDoc))
	})
	t.Run("row_5", func(t *testing.T) {
		e := ebEnv(t, nil)
		ebRecord(t, e, e.tip, "A", []string{"AC1=pass"})
		fixed(t, e, "A", ebFail(ebNoAC2, ebNoAC2Doc))
	})
	t.Run("row_9", func(t *testing.T) {
		e := ebEnv(t, nil)
		ebRecord(t, e, e.tip, "A", ebBoth)
		ebRecord(t, e, e.tip, "A", []string{"AC1=pass"})
		fixed(t, e, "A", ebFail(ebNoAC2, ebNoAC2Doc))
	})
}

func TestEvalBindingSeparate(t *testing.T) {
	t.Run("spec only ignores criteria", func(t *testing.T) {
		e := ebEnv(t, func(s map[string]any) { delete(s, ebCriteria) })
		ebRecord(t, e, e.tip, "A", []string{"AC9=fail"})
		ebMove(t, e, "verified", e.tip, ebPass)
	})
	t.Run("spec only checks the revision", func(t *testing.T) {
		e := ebEnv(t, func(s map[string]any) { delete(s, ebCriteria) })
		ebSet(t, e, "specRev=B")
		ebRecord(t, e, e.tip, "A", nil)
		ebMove(t, e, "verified", e.tip, ebFail(ebSpecDiffers, ebSpecDiffersDoc))
	})
	t.Run("criteria only ignores the revision", func(t *testing.T) {
		e := ebEnv(t, func(s map[string]any) { delete(s, ebSpec) })
		ebRecord(t, e, e.tip, "Z", ebBoth)
		ebMove(t, e, "verified", e.tip, ebPass)
	})
	t.Run("criteria only checks the criteria", func(t *testing.T) {
		e := ebEnv(t, func(s map[string]any) { delete(s, ebSpec) })
		ebRecord(t, e, e.tip, "Z", []string{"AC1=pass"})
		ebMove(t, e, "verified", e.tip, ebFail(ebNoAC2, ebNoAC2Doc))
	})
}

// The older rules still refuse a record that meets both options.
func TestEvalBindingOtherRules(t *testing.T) {
	cases := []struct {
		name, reason string
		extra        []string
	}{
		{"verdict", "verdict fail", []string{"--verdict", "fail"}},
		{"flake", "flake TestX has no disposition", []string{"--flake", "TestX"}},
		{"skip", "skip reason no-db", []string{"--skip", "no-db=1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := ebEnv(t, func(s map[string]any) { s["failSkips"] = []any{"no-db"} })
			// The later --verdict wins over the helper's own.
			ebRecord(t, e, e.tip, "A", ebBoth, c.extra...)
			ebMove(t, e, "verified", e.tip, ebFail(c.reason, ""))
		})
	}
}

func TestEvalBindingInvalidWorkflow(t *testing.T) {
	cases := []struct{ key, name, suggestion string }{
		{ebSpec, "", ""},
		{ebSpec, "specRv", "specRev"},
		{ebSpec, "title", ""},
		{ebSpec, "requiredCriteria", ""},
		{ebCriteria, "", ""},
		{ebCriteria, "requiredCriterea", "requiredCriteria"},
		{ebCriteria, "title", ""},
		{ebCriteria, "specRev", ""},
	}
	e := ebEnv(t, nil)
	ebRecord(t, e, e.tip, "A", ebBoth)
	good := e.env["RIG_WORKFLOW"]
	for _, c := range cases {
		t.Run(c.key+"="+c.name, func(t *testing.T) {
			bad := ebFlow(t, func(s map[string]any) { s[c.key] = c.name })
			data, err := os.ReadFile(bad)
			if err != nil {
				t.Fatal(err)
			}
			line := 1 + slices.IndexFunc(strings.Split(string(data), "\n"), func(l string) bool {
				return strings.Contains(l, `"`+c.key+`"`)
			})
			r := rig(t, e.repo, nil, e.env, "workflow", "validate", bad, "--json")
			var doc struct {
				Problems []struct {
					Path, Message, Suggestion string
					Line                      int
				}
			}
			if err := json.Unmarshal([]byte(r.out), &doc); r.code != 1 || err != nil || len(doc.Problems) != 1 {
				t.Fatalf("validate: %v: %+v", err, r)
			}
			p := doc.Problems[0]
			if p.Path != "evals.acceptance."+c.key || p.Line != line || p.Suggestion != c.suggestion {
				t.Errorf("problem = %+v, want line %d suggestion %q", p, line, c.suggestion)
			}

			e.env["RIG_WORKFLOW"] = bad
			defer func() { e.env["RIG_WORKFLOW"] = good }()
			if r := e.move(t, "verified", "--sha", e.tip); r.code == 0 {
				t.Errorf("moved under an invalid workflow: %+v", r)
			}
			e.env["RIG_WORKFLOW"] = good
			ebWantState(t, e, "open")
		})
	}
}

// ebVerified is a task moved to verified with a complete pass for A.
func ebVerified(t *testing.T) *cleanEnv {
	t.Helper()
	e := ebEnv(t, nil)
	ebRecord(t, e, e.tip, "A", ebBoth)
	ebMove(t, e, "verified", e.tip, ebPass)
	return e
}

// ebChange sets a field after verified; the state and the log of moves stay.
func ebChange(t *testing.T, e *cleanEnv, field string) {
	t.Helper()
	moves := ebTransitions(t, e)
	ebSet(t, e, field)
	ebWantState(t, e, "verified")
	if n := ebTransitions(t, e); n != moves {
		t.Errorf("transitions = %d, want %d", n, moves)
	}
}

func TestEvalBindingFenceSpec(t *testing.T) {
	e := ebVerified(t)
	ebChange(t, e, "specRev=B")
	ebMove(t, e, "done", "", ebFail(ebSpecDiffers, ebSpecDiffersDoc))
	ebRecord(t, e, e.tip, "B", ebBoth)
	ebMove(t, e, "done", "", ebPass)
}

func TestEvalBindingFenceCriteria(t *testing.T) {
	t.Run("added", func(t *testing.T) {
		e := ebVerified(t)
		ebChange(t, e, `requiredCriteria=["AC1","AC2","AC3"]`)
		ebMove(t, e, "done", "", ebFail(ebNoAC3, ebNoAC3Doc))
		ebRecord(t, e, e.tip, "A", []string{"AC1=pass", "AC2=pass", "AC3=pass"})
		ebMove(t, e, "done", "", ebPass)
	})
	t.Run("removed", func(t *testing.T) {
		e := ebVerified(t)
		ebChange(t, e, `requiredCriteria=["AC1"]`)
		ebMove(t, e, "done", "", ebFail(`unexpected criteria "AC2"`,
			`{"criteria":{"field":"requiredCriteria","unexpected":["AC2"]}}`))
		ebRecord(t, e, e.tip, "A", []string{"AC1=pass"})
		ebMove(t, e, "done", "", ebPass)
	})
	t.Run("reordered", func(t *testing.T) {
		e := ebVerified(t)
		ebChange(t, e, `requiredCriteria=["AC2","AC1"]`)
		ebMove(t, e, "done", "", ebPass)
	})
}

func TestEvalBindingFeature(t *testing.T) {
	r := rig(t, t.TempDir(), nil, nil, "features")
	if r.code != 0 || !slices.Contains(strings.Split(r.out, "\n"), "eval-requirements") {
		t.Fatalf("features: %+v", r)
	}
}
