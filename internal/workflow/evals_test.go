package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
)

const (
	shaOld  = "1111111111111111111111111111111111111111"
	shaHead = "2222222222222222222222222222222222222222"
)

// evalFlow gates implementing -> reviewed on a build record at the head and
// reviewed -> verified on the current claim.
const evalFlow = `{
  "name": "ev", "version": 1, "initial": "implementing",
  "states": {"implementing": {}, "reviewed": {}, "verified": {}},
  "evals": {"build": {"actors": ["builder"], "verdicts": ["done", "failed"], "pass": ["done"]}},
  "transitions": [
    {"from": "implementing", "to": "reviewed", "gates": [{"evals": ["build"]}]},
    {"from": "reviewed", "to": "verified", "gates": [{"claim": true}]},
    {"from": "verified", "to": "implementing"}
  ],
  "findings": {"severities": ["P1"]}
}`

func evalWorkflow(t *testing.T) *Workflow {
	t.Helper()
	w, err := Parse([]byte(evalFlow))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func headEnv(head string) Env {
	return Env{HeadSha: func(context.Context, store.Task) (string, error) { return head, nil }}
}

func buildEval(sha, verdict string) store.Eval {
	return store.Eval{EvalData: store.EvalData{Stage: "build", Verdict: verdict, Sha: sha}}
}

func firstResult(t *testing.T, w *Workflow, env Env, task store.Task, from string, args Args) GateResult {
	t.Helper()
	trs := w.Transitions(from)
	rs := w.Check(context.Background(), env, task, nil, trs[0], args)
	if len(rs) == 0 {
		t.Fatal("no gate results")
	}
	return rs[len(rs)-1]
}

func TestEvalsGateStaleHead(t *testing.T) {
	w := evalWorkflow(t)
	task := store.Task{State: "implementing", Evals: []store.Eval{buildEval(shaOld, "done")}}
	r := firstResult(t, w, headEnv(shaHead), task, "implementing", Args{})
	if r.OK || r.Code != errcode.EvidenceStale {
		t.Fatalf("result = %+v, want evidence-stale", r)
	}
	if len(r.Evidence) != 1 || r.Evidence[0].Stage != "build" || r.Evidence[0].Sha != shaOld || !strings.Contains(r.Evidence[0].Problem, shaHead) {
		t.Errorf("evidence = %+v", r.Evidence)
	}
}

func TestEvalsGateMissingBuild(t *testing.T) {
	w := evalWorkflow(t)
	task := store.Task{State: "implementing"}
	r := firstResult(t, w, headEnv(shaHead), task, "implementing", Args{})
	if r.OK || r.Code != errcode.EvidenceMissing || !strings.Contains(r.Message, "build") {
		t.Fatalf("result = %+v, want evidence-missing naming build", r)
	}
}

func TestClaimGateFencing(t *testing.T) {
	w := evalWorkflow(t)
	cases := []struct {
		name  string
		claim *store.Claim
		args  Args
		ok    bool
		code  errcode.Code
	}{
		{"no claim", nil, Args{}, true, ""},
		{"claimed, none given", &store.Claim{ID: "C1"}, Args{}, false, errcode.ClaimHeld},
		{"another id", &store.Claim{ID: "C1"}, Args{Claim: "C0"}, false, errcode.ClaimSuperseded},
		{"current id", &store.Claim{ID: "C1"}, Args{Claim: "C1"}, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := firstResult(t, w, Env{}, store.Task{State: "reviewed", Claim: c.claim}, "reviewed", c.args)
			if r.OK != c.ok || r.Code != c.code {
				t.Errorf("result = %+v, want ok=%v code=%q", r, c.ok, c.code)
			}
		})
	}
}

func TestStaleClaimRefusedWithoutClaimGate(t *testing.T) {
	w := evalWorkflow(t)
	task := store.Task{State: "verified", Claim: &store.Claim{ID: "C1"}}
	r := firstResult(t, w, Env{}, task, "verified", Args{Claim: "C0"})
	if r.OK || r.Gate != GateClaim || r.Code != errcode.ClaimSuperseded {
		t.Fatalf("result = %+v, want a failing claim-superseded", r)
	}
}

func TestEvalsGateNewestAtHeadDecides(t *testing.T) {
	w := evalWorkflow(t)
	run := func(evals ...store.Eval) (GateResult, store.Task) {
		task := store.Task{State: "implementing", Evals: evals}
		return firstResult(t, w, headEnv(shaHead), task, "implementing", Args{}), task
	}
	r, _ := run(buildEval(shaHead, "done"), buildEval(shaHead, "failed"))
	if r.OK || r.Code != errcode.EvidenceFailed {
		t.Errorf("fail after pass = %+v", r)
	}
	r, task := run(buildEval(shaHead, "failed"), buildEval(shaHead, "done"))
	if !r.OK {
		t.Errorf("pass after fail = %+v", r)
	}
	if len(task.Evals) != 2 {
		t.Errorf("superseded record dropped: %d records", len(task.Evals))
	}
	res := w.EvalsAt(task, shaHead)
	if len(res) != 1 || res[0].Status != EvalPass || res[0].Superseded != 1 || res[0].Record.Verdict != "done" {
		t.Errorf("EvalsAt = %+v", res)
	}
}

func TestEvalsAtStatuses(t *testing.T) {
	w := evalWorkflow(t)
	for name, c := range map[string]struct {
		evals []store.Eval
		want  string
	}{
		"missing": {nil, EvalMissing},
		"stale":   {[]store.Eval{buildEval(shaOld, "done")}, EvalStale},
		"fail":    {[]store.Eval{buildEval(shaHead, "failed")}, EvalFail},
		"pass":    {[]store.Eval{buildEval(shaHead, "done")}, EvalPass},
	} {
		t.Run(name, func(t *testing.T) {
			res := w.EvalsAt(store.Task{Evals: c.evals}, shaHead)
			if len(res) != 1 || res[0].Stage != "build" || res[0].Status != c.want {
				t.Errorf("EvalsAt = %+v, want %s", res, c.want)
			}
		})
	}
}

func TestEvalPassesRules(t *testing.T) {
	w := evalWorkflow(t)
	s := w.Evals["build"]
	s.Criteria, s.FailSkips = true, []string{"no-db"}
	w.Evals["build"] = s
	with := func(f func(*store.Eval)) store.Eval {
		e := buildEval(shaHead, "done")
		e.Criteria = map[string]string{"AC1": "done"}
		f(&e)
		return e
	}
	cases := []struct {
		name string
		e    store.Eval
		ok   bool
		why  string
	}{
		{"clean", with(func(*store.Eval) {}), true, ""},
		{"failing verdict", with(func(e *store.Eval) { e.Verdict = "failed" }), false, "verdict failed"},
		{"no criteria", with(func(e *store.Eval) { e.Criteria = nil }), false, "no criteria"},
		{"failing criterion", with(func(e *store.Eval) { e.Criteria["AC2"] = "failed" }), false, "AC2"},
		{"undispositioned flake", with(func(e *store.Eval) { e.Flakes = []store.Flake{{Test: "TestX"}} }), false, "TestX"},
		{"dispositioned flake", with(func(e *store.Eval) { e.Flakes = []store.Flake{{Test: "TestX", Disposition: "known"}} }), true, ""},
		{"fail skip", with(func(e *store.Eval) { e.Skips = []store.Skip{{Reason: "no-db", Count: 1}} }), false, "no-db"},
		{"other skip", with(func(e *store.Eval) { e.Skips = []store.Skip{{Reason: "slow", Count: 1}} }), true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := w.Passes("build", c.e); got != c.ok {
				t.Errorf("Passes = %v, want %v", got, c.ok)
			}
			task := store.Task{State: "implementing", Evals: []store.Eval{c.e}}
			r := firstResult(t, w, headEnv(shaHead), task, "implementing", Args{})
			if r.OK != c.ok {
				t.Fatalf("gate = %+v, want ok=%v", r, c.ok)
			}
			if !c.ok && (r.Code != errcode.EvidenceFailed || !strings.Contains(r.Message, c.why)) {
				t.Errorf("gate = %+v, want evidence-failed naming %q", r, c.why)
			}
		})
	}
}

func TestEvalsGateHeadMoved(t *testing.T) {
	w := evalWorkflow(t)
	w.AllTransitions[0].Takes = TakesSha
	task := store.Task{State: "implementing", Evals: []store.Eval{buildEval(shaHead, "done")}}
	r := firstResult(t, w, headEnv(shaHead), task, "implementing", Args{Sha: shaOld})
	if r.OK || r.Code != errcode.HeadMoved {
		t.Errorf("--sha off the head = %+v", r)
	}
	if r := firstResult(t, w, headEnv(shaHead), task, "implementing", Args{Sha: shaHead}); !r.OK {
		t.Errorf("--sha at the head = %+v", r)
	}
}

func TestEvalAllowed(t *testing.T) {
	w := evalWorkflow(t)
	w.Evals["build"] = Stage{
		Actors:   []EvalActor{{Name: "builder"}, {Name: "ci", Evidence: "https://ci/"}},
		Verdicts: []string{"done", "failed"}, Pass: []string{"done"},
	}
	cases := []struct {
		name, actor, verdict string
		evidence             []string
		ok                   bool
	}{
		{"listed", "builder", "done", nil, true},
		{"unlisted actor", "mallory", "done", nil, false},
		{"unlisted verdict", "builder", "maybe", nil, false},
		{"bound, no ref", "ci", "done", nil, false},
		{"bound, other ref", "ci", "done", []string{"file://x"}, false},
		{"bound, matching ref", "ci", "done", []string{"file://x", "https://ci/run/1"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := w.EvalAllowed("build", c.actor, c.verdict, c.evidence); (err == nil) != c.ok {
				t.Errorf("err = %v, want ok=%v", err, c.ok)
			}
		})
	}
	if err := w.EvalAllowed("nope", "builder", "done", nil); err == nil {
		t.Error("undeclared stage allowed")
	}
	if _, ok := w.EvalStage("build"); !ok {
		t.Error("EvalStage misses a declared stage")
	}
}

func TestValidateEvals(t *testing.T) {
	mutate := func(t *testing.T, f func(m map[string]any)) []Problem {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal([]byte(evalFlow), &m); err != nil {
			t.Fatal(err)
		}
		f(m)
		data, _ := json.Marshal(m)
		w, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		return w.Validate()
	}
	stage := func(m map[string]any) map[string]any { return m["evals"].(map[string]any)["build"].(map[string]any) }
	gate := func(m map[string]any, tr int) map[string]any {
		return m["transitions"].([]any)[tr].(map[string]any)["gates"].([]any)[0].(map[string]any)
	}
	cases := []struct {
		name string
		edit func(m map[string]any)
		path string
	}{
		{"no actors", func(m map[string]any) { stage(m)["actors"] = []any{} }, "evals.build.actors"},
		{"empty actor name", func(m map[string]any) { stage(m)["actors"] = []any{""} }, "evals.build.actors[0]"},
		{"empty evidence", func(m map[string]any) { stage(m)["actors"] = []any{map[string]any{"name": "a", "evidence": ""}} }, "evals.build.actors[0].evidence"},
		{"no verdicts", func(m map[string]any) { stage(m)["verdicts"] = []any{} }, "evals.build.verdicts"},
		{"no pass", func(m map[string]any) { stage(m)["pass"] = []any{} }, "evals.build.pass"},
		{"pass outside verdicts", func(m map[string]any) { stage(m)["pass"] = []any{"done", "great"} }, "evals.build.pass[1]"},
		{"empty failSkip", func(m map[string]any) { stage(m)["failSkips"] = []any{""} }, "evals.build.failSkips[0]"},
		{"undeclared stage", func(m map[string]any) { gate(m, 0)["evals"] = []any{"deploy"} }, "transitions[0].gates[0].evals[0]"},
		{"empty stage list", func(m map[string]any) { gate(m, 0)["evals"] = []any{} }, "transitions[0].gates[0]"},
		{"claim false", func(m map[string]any) { gate(m, 1)["claim"] = false }, "transitions[1].gates[0]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ps := mutate(t, c.edit)
			for _, p := range ps {
				if p.Path == c.path {
					return
				}
			}
			t.Errorf("no problem at %s in %v", c.path, ps)
		})
	}
	if ps := mutate(t, func(map[string]any) {}); len(ps) != 0 {
		t.Errorf("valid evals workflow: %v", ps)
	}
}

func TestEvalGatesInViews(t *testing.T) {
	w := evalWorkflow(t)
	if got := edgeLabel(w.AllTransitions[0]); !strings.Contains(got, "evals build") {
		t.Errorf("evals label = %q", got)
	}
	if got := edgeLabel(w.AllTransitions[1]); !strings.Contains(got, "claim") {
		t.Errorf("claim label = %q", got)
	}
	for _, g := range []Gate{w.AllTransitions[0].Gates[0], w.AllTransitions[1].Gates[0]} {
		if s := gateSentence(g); strings.HasPrefix(s, "needs gate ") {
			t.Errorf("no sentence for %s", g.Kind)
		}
	}
	rep, err := w.Try(context.Background(), memstore.New(store.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range rep.Moves {
		if m.Status != MoveOK {
			t.Errorf("move %s -> %s: %s", m.From, m.To, m.Why)
		}
	}
}

func TestEventsRecordClaim(t *testing.T) {
	w := evalWorkflow(t)
	task := store.Task{State: "reviewed", Claim: &store.Claim{ID: "C1"}}
	evs, err := w.Events(task, "", w.AllTransitions[1], "verified", Args{Claim: "C1"})
	if err != nil {
		t.Fatal(err)
	}
	var d store.TransitionData
	if err := json.Unmarshal(evs[0].Data, &d); err != nil || d.Claim != "C1" {
		t.Errorf("transition data = %+v, %v", d, err)
	}
}

func TestSchemaCoversEvalsAndClaimGates(t *testing.T) {
	root := loadSchema(t)
	v := decodeAny(t, []byte(evalFlow))
	v["evals"].(map[string]any)["build"].(map[string]any)["actors"] = []any{"builder", map[string]any{"name": "ci", "evidence": "https://ci/"}}
	if err := check(root, root, v, "$"); err != nil {
		t.Errorf("schema rejects a valid evals workflow: %v", err)
	}
	v["evals"].(map[string]any)["build"].(map[string]any)["bogus"] = true
	if err := check(root, root, v, "$"); err == nil {
		t.Error("schema accepts an unknown stage key")
	}
}

func TestEvalActorMarshalKeepsForm(t *testing.T) {
	in := `[ "builder", {"name":"ci","evidence":"https://ci/"} ]`
	var actors []EvalActor
	if err := json.Unmarshal([]byte(in), &actors); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(actors)
	if err != nil {
		t.Fatal(err)
	}
	if want := `["builder",{"name":"ci","evidence":"https://ci/"}]`; string(out) != want {
		t.Fatalf("got %s want %s", out, want)
	}
}
