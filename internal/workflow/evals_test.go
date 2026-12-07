package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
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
