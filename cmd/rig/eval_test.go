package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// evalEnv is cleanEnv with the v6-gates workflow.
type evalEnv struct {
	*cleanEnv
}

func newEvalEnv(t *testing.T) *evalEnv {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the merge gate runs sh")
	}
	p, err := filepath.Abs(filepath.Join("testdata", "v6-gates.json"))
	if err != nil {
		t.Fatal(err)
	}
	return &evalEnv{newCleanEnv(t, p, false, false)}
}

// as runs rig as actor.
func (e *evalEnv) as(t *testing.T, actor string, args ...string) result {
	t.Helper()
	env := map[string]string{"RIG_ACTOR": actor}
	for k, v := range e.env {
		env[k] = v
	}
	return rig(t, e.repo, nil, env, args...)
}

// add records a verdict at sha as actor.
func (e *evalEnv) add(t *testing.T, actor, stage, verdict, sha string, extra ...string) result {
	t.Helper()
	args := append([]string{"eval", "add", "x", "--stage", stage, "--verdict", verdict, "--sha", sha, "--json"}, extra...)
	return e.as(t, actor, args...)
}

func (e *evalEnv) list(t *testing.T, extra ...string) []map[string]any {
	t.Helper()
	r := e.as(t, "orchestrator", append([]string{"eval", "list", "x", "--json"}, extra...)...)
	var rows []map[string]any
	if r.code != 0 || r.errOut != "" || json.Unmarshal([]byte(r.out), &rows) != nil {
		t.Fatalf("eval list: %+v", r)
	}
	return rows
}

// passAll records every stage the gates ask for at sha.
func (e *evalEnv) passAll(t *testing.T, sha string) {
	t.Helper()
	for _, c := range [][]string{
		{"implementer", "build", "done"}, {"code-reviewer", "code-review", "clean"},
		{"tester", "tester", "pass"}, {"pr-reviewer", "pr-review", "clean"},
	} {
		if r := e.add(t, c[0], c[1], c[2], sha); r.code != 0 {
			t.Fatalf("%v: %+v", c, r)
		}
	}
	if r := e.add(t, "acceptance", "acceptance", "pass", sha, "--criterion", "AC1=pass"); r.code != 0 {
		t.Fatalf("acceptance: %+v", r)
	}
}

func (e *evalEnv) moveAs(t *testing.T, state string, extra ...string) result {
	t.Helper()
	return e.as(t, "orchestrator", append([]string{"task", "move", "x", state, "--json"}, extra...)...)
}

// errDoc returns the failure document's error object.
func evalErr(t *testing.T, r result) map[string]any {
	t.Helper()
	d, _ := oneDoc(t, r.out)["error"].(map[string]any)
	return d
}

func evalGateCodes(d map[string]any) []string {
	var out []string
	gs, _ := d["gates"].([]any)
	for _, g := range gs {
		if c, _ := g.(map[string]any)["code"].(string); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func TestEvalAddRecordsEveryFlag(t *testing.T) {
	e := newEvalEnv(t)
	r := e.add(t, "acceptance", "acceptance", "pass", e.tip, "--evidence", "log:1", "--evidence=log:2",
		"--base", e.base(t), "--mode", "incremental", "--range", e.base(t)+".."+e.tip, "--spec", "rev1", "--run", "r7",
		"--criterion", "AC1=pass", "--criterion", "AC2=fail", "--flake", "TestA=known", "--flake", "TestB",
		"--skip", "slow=3", "--skip", "env=1")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(r.out), &rec); err != nil {
		t.Fatal(err)
	}
	rows := e.list(t)
	if len(rows) != 1 {
		t.Fatalf("rows = %v", rows)
	}
	row := rows[0]
	for _, k := range []string{"id", "short", "stage", "verdict", "sha", "base", "mode", "range", "spec", "run",
		"criteria", "flakes", "skips", "evidence", "task", "actor", "created", "superseded", "stale"} {
		if _, ok := row[k]; !ok {
			t.Errorf("list lacks %s: %v", k, row)
		}
	}
	if row["actor"] != "acceptance" || row["id"] != rec["id"] || row["stale"] != false {
		t.Errorf("row = %v", row)
	}
	if ev, _ := row["evidence"].([]any); len(ev) != 2 || ev[1] != "log:2" {
		t.Errorf("evidence = %v", row["evidence"])
	}
	if fl, _ := row["flakes"].([]any); len(fl) != 2 {
		t.Errorf("flakes = %v", row["flakes"])
	}
	// origin is a local path, which has no repo key.
	if _, has := row["repo"]; has {
		t.Errorf("repo = %v", row["repo"])
	}
}

func TestEvalAddRecordsRepoKey(t *testing.T) {
	e := newEvalEnv(t)
	gitc(t, e.repo, "remote", "set-url", "origin", "https://github.com/o/r.git")
	if r := e.add(t, "tester", "tester", "pass", e.tip); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if rows := e.list(t); len(rows) != 1 || rows[0]["repo"] != "github.com/o/r" {
		t.Fatalf("rows = %v", rows)
	}
}

func TestEvalAddText(t *testing.T) {
	e := newEvalEnv(t)
	r := e.as(t, "tester", "eval", "add", "x", "--stage", "tester", "--verdict", "pass", "--sha", e.tip)
	if r.code != 0 || !strings.Contains(r.out, e.tip) || r.errOut != "" {
		t.Fatalf("%+v", r)
	}
	r = e.as(t, "tester", "eval", "list", "x")
	if r.code != 0 || !strings.Contains(r.out, "tester  pass  "+e.tip) {
		t.Fatalf("%+v", r)
	}
}

func TestEvalAddRefusals(t *testing.T) {
	e := newEvalEnv(t)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	claimID, _ := e.show(t)["id"].(string)
	absent := strings.Repeat("a", 40)
	cases := []struct {
		name  string
		actor string
		args  []string
		exit  int
		code  string
	}{
		{"unknown stage", "tester", []string{"--stage", "deploy", "--verdict", "pass", "--sha", e.tip}, 1, "eval-refused"},
		{"actor not allowed", "tester", []string{"--stage", "code-review", "--verdict", "clean", "--sha", e.tip}, 1, "eval-refused"},
		{"verdict not allowed", "tester", []string{"--stage", "tester", "--verdict", "great", "--sha", e.tip}, 1, "eval-refused"},
		{"short sha", "tester", []string{"--stage", "tester", "--verdict", "pass", "--sha", e.tip[:12]}, 2, "usage"},
		{"absent sha", "tester", []string{"--stage", "tester", "--verdict", "pass", "--sha", absent}, 1, "sha-unknown"},
		{"fenced without claim", "implementer", []string{"--stage", "build", "--verdict", "done", "--sha", e.tip}, 1, "claim-held"},
		{"old claim", "implementer", []string{"--stage", "build", "--verdict", "done", "--sha", e.tip, "--claim", "nope"}, 1, "claim-superseded"},
		{"criterion without verdict", "acceptance", []string{"--stage", "acceptance", "--verdict", "pass", "--sha", e.tip, "--criterion", "AC1"}, 2, "usage"},
		{"duplicate criterion", "acceptance", []string{"--stage", "acceptance", "--verdict", "pass", "--sha", e.tip, "--criterion", "A=pass", "--criterion", "A=fail"}, 2, "usage"},
		{"skip count", "tester", []string{"--stage", "tester", "--verdict", "pass", "--sha", e.tip, "--skip", "slow=many"}, 2, "usage"},
		{"empty flake", "tester", []string{"--stage", "tester", "--verdict", "pass", "--sha", e.tip, "--flake", "=x"}, 2, "usage"},
		{"bad mode", "tester", []string{"--stage", "tester", "--verdict", "pass", "--sha", e.tip, "--mode", "half"}, 2, "usage"},
		{"flag without value", "tester", []string{"--stage", "tester", "--verdict", "pass", "--sha", e.tip, "--evidence"}, 2, "usage"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := e.as(t, c.actor, append([]string{"eval", "add", "x", "--json"}, c.args...)...)
			if r.code != c.exit || evalErr(t, r)["code"] != c.code {
				t.Fatalf("%+v", r)
			}
		})
	}
	if rows := e.list(t); len(rows) != 0 {
		t.Fatalf("refusals wrote: %v", rows)
	}
	if r := e.add(t, "implementer", "build", "done", e.tip, "--claim", claimID); r.code != 0 {
		t.Fatalf("current claim: %+v", r)
	}
}

func TestEvalBuildByOrchestratorNeedsImport(t *testing.T) {
	e := newEvalEnv(t)
	if r := e.add(t, "orchestrator", "build", "done", e.tip); r.code != 1 || evalErr(t, r)["code"] != "eval-refused" {
		t.Fatalf("no evidence: %+v", r)
	}
	if r := e.add(t, "orchestrator", "build", "done", e.tip, "--evidence", "import:12"); r.code != 0 {
		t.Fatalf("with evidence: %+v", r)
	}
}

func TestEvalGatesRefuseWithoutEvidence(t *testing.T) {
	e := newEvalEnv(t)
	r := e.moveAs(t, "reviewed")
	d := evalErr(t, r)
	if r.code != 1 || d["code"] != "gate-refused" || !strings.Contains(r.out, "build") || !strings.Contains(r.out, e.tip) {
		t.Fatalf("reviewed: %+v", r)
	}
	if c := evalGateCodes(d); len(c) != 1 || c[0] != "evidence-missing" {
		t.Fatalf("gate codes = %v", c)
	}
	e.passAll(t, e.tip)
	if r := e.moveAs(t, "reviewed"); r.code != 0 {
		t.Fatalf("reviewed with evidence: %+v", r)
	}
	if r := e.moveAs(t, "verified", "--sha", e.tip); r.code != 0 {
		t.Fatalf("verified with evidence: %+v", r)
	}
	if r := e.moveAs(t, "pr_open", "--pr", "1"); r.code != 0 {
		t.Fatalf("pr_open: %+v", r)
	}
	if r := e.moveAs(t, "ci_green", "--sha", e.tip); r.code != 0 {
		t.Fatalf("ci_green: %+v", r)
	}
	if r := e.moveAs(t, "ready"); r.code != 0 {
		t.Fatalf("ready with evidence: %+v", r)
	}
	r = e.moveAs(t, "merged", "--sha", e.tip)
	if r.code != 1 || evalErr(t, r)["code"] != "gate-refused" || !strings.Contains(strings.Join(evalGateCodes(evalErr(t, r)), " "), "command-refused") {
		t.Fatalf("merged without its command gate: %+v", r)
	}
	if err := os.WriteFile(filepath.Join(e.repo, ".merge-ok"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := e.moveAs(t, "merged", "--sha", e.tip); r.code != 0 {
		t.Fatalf("merged: %+v", r)
	}
}

func TestEvalReadyRefusedWithoutPrReview(t *testing.T) {
	e := newEvalEnv(t)
	e.passAll(t, e.tip)
	e.moveAs(t, "reviewed")
	e.moveAs(t, "verified", "--sha", e.tip)
	e.moveAs(t, "pr_open", "--pr", "1")
	e.moveAs(t, "ci_green", "--sha", e.tip)
	if r := e.add(t, "pr-reviewer", "pr-review", "changes", e.tip); r.code != 0 {
		t.Fatal(r)
	}
	r := e.moveAs(t, "ready")
	if c := evalGateCodes(evalErr(t, r)); r.code != 1 || len(c) != 1 || c[0] != "evidence-failed" {
		t.Fatalf("%+v", r)
	}
}

func TestEvalStaleAfterNewCommit(t *testing.T) {
	e := newEvalEnv(t)
	e.passAll(t, e.tip)
	if r := e.moveAs(t, "reviewed"); r.code != 0 {
		t.Fatal(r)
	}
	gitc(t, e.wt, "commit", "-q", "--allow-empty", "-m", "more")
	newTip := gitc(t, e.wt, "rev-parse", "HEAD")
	r := e.moveAs(t, "verified", "--sha", newTip)
	if c := evalGateCodes(evalErr(t, r)); r.code != 1 || len(c) == 0 || c[0] != "evidence-stale" {
		t.Fatalf("%+v", r)
	}
	for _, row := range e.list(t) {
		if row["stale"] != true || row["staleReason"] != "older" {
			t.Errorf("row = %v", row)
		}
	}
}

func TestEvalMissingCommitListsStale(t *testing.T) {
	e := newEvalEnv(t)
	e.add(t, "implementer", "build", "done", e.tip)
	e.add(t, "code-reviewer", "code-review", "clean", e.tip)
	e.add(t, "acceptance", "acceptance", "pass", e.tip, "--criterion", "AC1=pass")
	e.moveAs(t, "reviewed")
	gitc(t, e.wt, "commit", "-q", "--allow-empty", "-m", "lost")
	lost := gitc(t, e.wt, "rev-parse", "HEAD")
	if r := e.add(t, "tester", "tester", "pass", lost); r.code != 0 {
		t.Fatal(r)
	}
	gitc(t, e.wt, "reset", "-q", "--hard", e.tip)
	gitc(t, e.wt, "reflog", "expire", "--expire=now", "--all")
	gitc(t, e.wt, "gc", "-q", "--prune=now")
	rows := e.list(t)
	var found bool
	for _, row := range rows {
		if row["sha"] == lost {
			found = true
			if row["stale"] != true || row["staleReason"] != "missing" {
				t.Errorf("row = %v", row)
			}
		}
	}
	if !found {
		t.Fatalf("rows = %v", rows)
	}
	// The tester's only record is the lost one, so the move it would allow is refused.
	r := e.moveAs(t, "verified", "--sha", e.tip)
	if r.code != 1 || evalErr(t, r)["code"] != "gate-refused" {
		t.Fatalf("%+v", r)
	}
}

func TestEvalListFiltersAndSupersedes(t *testing.T) {
	e := newEvalEnv(t)
	e.add(t, "tester", "tester", "fail", e.tip)
	e.add(t, "tester", "tester", "pass", e.tip)
	e.add(t, "code-reviewer", "code-review", "clean", e.tip)
	rows := e.list(t, "--stage", "tester")
	if len(rows) != 2 || rows[0]["superseded"] != true || rows[1]["superseded"] != false || rows[0]["verdict"] != "fail" {
		t.Fatalf("rows = %v", rows)
	}
	if rows := e.list(t); len(rows) != 3 {
		t.Fatalf("rows = %v", rows)
	}
}

func TestEvalAddAfterTakeOverRefusesOldClaim(t *testing.T) {
	e := newEvalEnv(t)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	oldID, _ := e.show(t)["id"].(string)
	e.env["HOME"] = t.TempDir()
	e.env["USERPROFILE"] = e.env["HOME"]
	if r := e.claim(t, "take-over", "x", "--expect", oldID, "--pid", me(), "--session", "b"); r.code != 0 {
		t.Fatalf("take-over: %+v", r)
	}
	r := e.add(t, "implementer", "build", "done", e.tip, "--claim", oldID)
	if r.code != 1 || evalErr(t, r)["code"] != "claim-superseded" {
		t.Fatalf("%+v", r)
	}
	if rows := e.list(t); len(rows) != 0 {
		t.Fatalf("refusal wrote: %v", rows)
	}
}

func TestEvalListUnknownTask(t *testing.T) {
	e := newEvalEnv(t)
	r := e.as(t, "x", "eval", "list", "nope", "--json")
	if r.code != 2 || evalErr(t, r)["code"] != "unknown-task" {
		t.Fatalf("%+v", r)
	}
}

func TestEvalGroupHelp(t *testing.T) {
	r := rig(t, t.TempDir(), nil, nil, "help", "eval")
	if r.code != 0 || !strings.Contains(r.out, "rig eval add") || !strings.Contains(r.out, "rig eval list") {
		t.Fatalf("%+v", r)
	}
	if r := rig(t, t.TempDir(), nil, nil, "eval", "frob"); r.code != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestFeaturesListEvals(t *testing.T) {
	r := rig(t, t.TempDir(), nil, nil, "features")
	for _, f := range []string{"evals", "head-awareness"} {
		if !strings.Contains(r.out, f+"\n") {
			t.Errorf("no %s in %q", f, r.out)
		}
	}
}

// Without the new keys, a task's requiredCriteria changes nothing: criteria
// asks only that those recorded pass.
func TestEvalLegacyCriteria(t *testing.T) {
	e := ebEnv(t, func(s map[string]any) {
		delete(s, ebSpec)
		delete(s, ebCriteria)
		s["criteria"] = true
	})
	ebRecord(t, e, e.tip, "", []string{"AC1=pass"})
	ebMove(t, e, "verified", e.tip, ebPass)
}
