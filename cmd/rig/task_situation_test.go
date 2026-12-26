package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/forge/forgetest"
)

func sitEnv(t *testing.T) *cleanEnv {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", "situation-workflow.json"))
	if err != nil {
		t.Fatal(err)
	}
	return newCleanEnv(t, p, false, false)
}

// sit runs `task situation x` with the fake forge f and decodes the document.
func (e *cleanEnv) sit(t *testing.T, f *forgetest.Forge, args ...string) (map[string]any, result) {
	t.Helper()
	r := rig(t, e.repo, f, e.env, append([]string{"task", "situation", "x"}, args...)...)
	if r.code != 0 {
		return nil, r
	}
	if r.errOut != "" {
		t.Fatalf("stderr: %q", r.errOut)
	}
	return oneDoc(t, r.out), r
}

func (e *cleanEnv) mustSit(t *testing.T, args ...string) map[string]any {
	t.Helper()
	d, r := e.sit(t, nil, append([]string{"--offline"}, args...)...)
	if d == nil {
		t.Fatalf("situation: %+v", r)
	}
	return d
}

func (e *cleanEnv) as(t *testing.T, actor string, args ...string) result {
	t.Helper()
	env := map[string]string{"RIG_ACTOR": actor}
	for k, v := range e.env {
		env[k] = v
	}
	return rig(t, e.repo, nil, env, args...)
}

func (e *cleanEnv) evalAdd(t *testing.T, actor, stage, verdict, sha string) {
	t.Helper()
	if r := e.as(t, actor, "eval", "add", "x", "--stage", stage, "--verdict", verdict, "--sha", sha, "--json"); r.code != 0 {
		t.Fatalf("eval add %s: %+v", stage, r)
	}
}

func (e *cleanEnv) mustRig(t *testing.T, args ...string) result {
	t.Helper()
	r := e.as(t, "orchestrator", args...)
	if r.code != 0 {
		t.Fatalf("%v: %+v", args, r)
	}
	return r
}

func evalByStage(t *testing.T, d map[string]any, stage string) map[string]any {
	t.Helper()
	rows, _ := d["evals"].([]any)
	for _, r := range rows {
		if m, _ := r.(map[string]any); m["stage"] == stage {
			return m
		}
	}
	t.Fatalf("no stage %s in %v", stage, rows)
	return nil
}

// AC1: every field is present for a task in each state.
func TestSituationEveryState(t *testing.T) {
	for _, state := range []string{"implementing", "reviewed", "verified", "pr_open", "ci_green", "ready", "merged", "dropped", "stopped"} {
		t.Run(state, func(t *testing.T) {
			e := sitEnv(t)
			switch state {
			case "reviewed":
				e.evalAdd(t, "implementer", "build", "done", e.tip)
				e.evalAdd(t, "code-reviewer", "code-review", "clean", e.tip)
				e.mustRig(t, "task", "move", "x", "reviewed")
			case "verified", "ci_green", "merged":
				e.mustRig(t, "task", "move", "x", state, "--sha", e.tip)
			case "pr_open":
				e.mustRig(t, "task", "move", "x", "verified", "--sha", e.tip)
				e.mustRig(t, "task", "move", "x", "pr_open", "--pr", "7")
			case "stopped", "dropped":
				e.mustRig(t, "task", "move", "x", state, "--reason", "r")
			case "ready":
				e.mustRig(t, "task", "move", "x", "ready")
			}
			d := e.mustSit(t)
			for _, k := range []string{"task", "state", "head", "shas", "evals", "findings", "claim", "budgets", "pr", "prComments"} {
				if _, ok := d[k]; !ok {
					t.Errorf("no field %s in %v", k, d)
				}
			}
			if got := d["state"].(map[string]any)["recorded"]; got != state {
				t.Errorf("recorded = %v, want %s", got, state)
			}
			if d["head"].(map[string]any)["sha"] != e.tip || d["claim"] != nil || d["prComments"] != nil {
				t.Errorf("head, claim or prComments: %v", d)
			}
			if (d["pr"] != nil) != (state == "pr_open") {
				t.Errorf("pr = %v in %s", d["pr"], state)
			}
			if n := len(d["evals"].([]any)); n != 3 {
				t.Errorf("%d evals, want the 3 declared stages", n)
			}
		})
	}
}

// AC2: pass at the head, stale after a new commit, missing without a record,
// and the superseded count.
func TestSituationEvals(t *testing.T) {
	e := sitEnv(t)
	e.evalAdd(t, "code-reviewer", "code-review", "changes", e.tip)
	e.evalAdd(t, "code-reviewer", "code-review", "clean", e.tip)
	e.evalAdd(t, "tester", "tester", "pass", e.tip)
	d := e.mustSit(t)
	cr := evalByStage(t, d, "code-review")
	if cr["status"] != "pass" || cr["superseded"] != float64(1) || cr["record"].(map[string]any)["verdict"] != "clean" {
		t.Errorf("code-review = %v", cr)
	}
	if b := evalByStage(t, d, "build"); b["status"] != "missing" || b["record"] != nil {
		t.Errorf("build = %v", b)
	}
	commitIn(t, e.wt, "g.txt", "g\n")
	d = e.mustSit(t)
	if s := evalByStage(t, d, "tester"); s["status"] != "stale" || s["staleReason"] != "older" {
		t.Errorf("tester after a new commit = %v", s)
	}
}

// AC3: open blocking findings by route; fixed and non-blocking ones are left out.
func TestSituationBlockingFindings(t *testing.T) {
	e := sitEnv(t)
	add := func(sev, summary string, extra ...string) string {
		r := e.mustRig(t, append([]string{"finding", "add", "x", "--severity", sev, "--summary", summary, "--json"}, extra...)...)
		var out struct{ Finding struct{ Short string } }
		if err := json.Unmarshal([]byte(r.out), &out); err != nil || out.Finding.Short == "" {
			t.Fatalf("finding add output: %s", r.out)
		}
		return out.Finding.Short
	}
	a := add("P1", "one", "--field", "route=implementer")
	b := add("P2", "two", "--field", "route=orchestrator")
	c := add("P2", "three")
	add("P3", "minor")
	fixed := add("P1", "gone", "--field", "route=implementer")
	e.mustRig(t, "finding", "set", "x", fixed, "--status", "fixed")
	f := e.mustSit(t)["findings"].(map[string]any)
	got := f["blocking"].(map[string]any)
	want := map[string]string{"implementer": a, "orchestrator": b, "none": c}
	if len(got) != 3 {
		t.Fatalf("blocking = %v", got)
	}
	for route, short := range want {
		ids, _ := got[route].([]any)
		if len(ids) != 1 || ids[0] != short {
			t.Errorf("blocking[%s] = %v, want [%s]", route, ids, short)
		}
	}
	if f["open"] != float64(4) {
		t.Errorf("open = %v", f["open"])
	}
}

// AC4: own, live, dead and unknown.
func TestSituationClaimJudgement(t *testing.T) {
	e := sitEnv(t)
	child, stop := claimChild(t)
	e.mustRig(t, "task", "claim", "x", "--pid", strconv.Itoa(child), "--session", "other")
	judge := func(env *cleanEnv, args ...string) string {
		d := env.mustSit(t, args...)
		c, _ := d["claim"].(map[string]any)
		return c["judgement"].(string)
	}
	if got := judge(e, "--pid", me(), "--session", "mine"); got != "live" {
		t.Errorf("another live session = %s", got)
	}
	if got := judge(e); got != "live" {
		t.Errorf("no pid = %s, want live", got)
	}
	if got := judge(e, "--pid", strconv.Itoa(child), "--session", "other"); got != "own" {
		t.Errorf("the holder itself = %s", got)
	}
	other := *e
	other.env = map[string]string{"RIG_WORKFLOW": e.env["RIG_WORKFLOW"], "HOME": t.TempDir(), "USERPROFILE": t.TempDir()}
	if got := judge(&other, "--pid", me()); got != "unknown" {
		t.Errorf("another machine = %s", got)
	}
	stop()
	if got := judge(e, "--pid", me(), "--session", "mine"); got != "dead" {
		t.Errorf("exited pid = %s", got)
	}
}

// AC4: a pid that is not running or not a number is no asker: exit 0, and an
// unknown task still reports unknown-task.
func TestSituationDeadPid(t *testing.T) {
	e := sitEnv(t)
	child, stop := claimChild(t)
	stop()
	for _, pid := range []string{strconv.Itoa(child), "abc"} {
		r := rig(t, e.repo, nil, e.env, "task", "situation", "x", "--pid", pid, "--offline")
		if r.code != 0 {
			t.Fatalf("pid %s: %+v", pid, r)
		}
		r = rig(t, e.repo, nil, e.env, "task", "situation", "nope", "--pid", pid, "--json")
		if r.code == 0 || !strings.Contains(r.out+r.errOut, "unknown-task") {
			t.Fatalf("unknown task, pid %s: %+v", pid, r)
		}
	}
}

// AC5: a claim or eval whose commit is gone reports staleReason missing, exit 0.
func TestSituationMissingCommit(t *testing.T) {
	e := sitEnv(t)
	gone := commitIn(t, e.wt, "g.txt", "g\n")
	e.mustRig(t, "task", "claim", "x", "--pid", me(), "--session", "mine")
	e.evalAdd(t, "tester", "tester", "pass", gone)
	gitc(t, e.wt, "reset", "-q", "--hard", e.tip)
	commitIn(t, e.wt, "h.txt", "h\n")
	gitc(t, e.wt, "reflog", "expire", "--expire=now", "--all")
	gitc(t, e.wt, "gc", "-q", "--prune=now")
	d := e.mustSit(t, "--pid", me(), "--session", "mine")
	if c := d["claim"].(map[string]any); c["staleReason"] != "missing" || c["sha"] != gone {
		t.Errorf("claim = %v", c)
	}
	if s := evalByStage(t, d, "tester"); s["status"] != "stale" || s["staleReason"] != "missing" {
		t.Errorf("tester = %v", s)
	}
}

// AC6: budgets match the counters; the pr comes from the forge, and a failing
// forge or --offline gives available false with exit 0.
func TestSituationBudgetsAndPR(t *testing.T) {
	e := sitEnv(t)
	for i := 0; i < 2; i++ {
		e.mustRig(t, "task", "spend", "x", "restarts", "--reason", "r")
	}
	e.mustRig(t, "task", "move", "x", "verified", "--sha", e.tip)
	e.mustRig(t, "task", "move", "x", "pr_open", "--pr", "7")
	f := &forgetest.Forge{PRs: []forge.PullRequest{{Number: 7, State: forge.StateOpen, HeadSHA: e.tip}}}
	d, r := e.sit(t, f)
	if d == nil {
		t.Fatalf("%+v", r)
	}
	b := d["budgets"].([]any)
	if len(b) != 1 || b[0].(map[string]any)["spent"] != float64(2) || b[0].(map[string]any)["cap"] != float64(3) || b[0].(map[string]any)["left"] != float64(1) {
		t.Errorf("budgets = %v", b)
	}
	pr := d["pr"].(map[string]any)
	at, _ := pr["headAtShas"].([]any)
	if pr["available"] != true || pr["number"] != float64(7) || pr["state"] != string(forge.StateOpen) || pr["headSha"] != e.tip || len(at) != 2 || at[0] != "pr_open" || at[1] != "verified" {
		t.Errorf("pr = %v", pr)
	}
	for name, args := range map[string][]string{"offline": {"--offline"}, "failing forge": nil} {
		t.Run(name, func(t *testing.T) {
			ff := &forgetest.Forge{Err: errors.New("down")}
			if name == "offline" {
				ff = nil
			}
			d, r := e.sit(t, ff, args...)
			if d == nil {
				t.Fatalf("%+v", r)
			}
			pr := d["pr"].(map[string]any)
			if pr["available"] != false || pr["error"] != "forge-unavailable" || pr["number"] != float64(7) {
				t.Errorf("pr = %v", pr)
			}
		})
	}
}

// AC7: the command writes nothing.
func TestSituationWritesNothing(t *testing.T) {
	e := sitEnv(t)
	e.mustRig(t, "task", "spend", "x", "restarts", "--reason", "r")
	e.mustRig(t, "task", "claim", "x", "--pid", me())
	snap := func() string {
		return e.mustRig(t, "task", "log", "x", "--json").out + gitc(t, e.repo, "for-each-ref")
	}
	before := snap()
	e.mustSit(t, "--pid", me())
	if after := snap(); after != before {
		t.Errorf("the log changed:\n%s\n--\n%s", before, after)
	}
}

func TestSituationUsageAndUnknownTask(t *testing.T) {
	e := sitEnv(t)
	for name, args := range map[string][]string{
		"no task":      {"task", "situation"},
		"two tasks":    {"task", "situation", "x", "y"},
		"unknown task": {"task", "situation", "nope", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			if r := rig(t, e.repo, nil, e.env, args...); r.code != 2 {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestSituationIsAFeature(t *testing.T) {
	if r := rig(t, t.TempDir(), nil, nil, "features"); !strings.Contains(r.out, "situation") {
		t.Fatalf("%+v", r)
	}
}

// worktreeOf runs `task situation` for task from dir and returns
// head.worktree, which must be present.
func (e *cleanEnv) worktreeOf(t *testing.T, dir, task string) string {
	t.Helper()
	r := rig(t, dir, nil, e.env, "task", "situation", task, "--offline")
	if r.code != 0 {
		t.Fatalf("situation %s: %+v", task, r)
	}
	h, _ := oneDoc(t, r.out)["head"].(map[string]any)
	got, ok := h["worktree"].(string)
	if !ok {
		t.Fatalf("no head.worktree in %v", h)
	}
	return got
}

func samePath(t *testing.T, got, want string) {
	t.Helper()
	g, gerr := filepath.EvalSymlinks(got)
	w, werr := filepath.EvalSymlinks(want)
	if gerr != nil || werr != nil || g != w || !filepath.IsAbs(got) || got != filepath.Clean(got) {
		t.Errorf("head.worktree = %q, want %q (%v, %v)", got, want, gerr, werr)
	}
}

// 160 AC1: the worktree of `task start`, and the main checkout.
func TestSituationWorktree(t *testing.T) {
	e := sitEnv(t)
	e.mustRig(t, "task", "new", "--slug", "z", "--title", "Z")
	out := e.mustRig(t, "task", "start", "z", "--task-file", "docs/plan/tasks/07-foo.md").out
	var started string
	for _, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(line, "WORKTREE:"); ok {
			started = strings.TrimSpace(p)
		}
	}
	if started == "" {
		t.Fatalf("no WORKTREE in %q", out)
	}
	samePath(t, e.worktreeOf(t, e.repo, "z"), started)

	gitc(t, e.repo, "worktree", "remove", "--force", e.wt)
	gitc(t, e.repo, "checkout", "-q", "task/x")
	samePath(t, e.worktreeOf(t, e.repo, "x"), e.repo)
}

// 160 AC2: empty with no branch, a branch checked out nowhere, and a
// worktree whose folder is gone, locked or not.
func TestSituationWorktreeEmpty(t *testing.T) {
	cases := map[string]func(t *testing.T, e *cleanEnv){
		"no branch": func(t *testing.T, e *cleanEnv) {
			t.Helper()
			gitc(t, e.repo, "worktree", "remove", "--force", e.wt)
			gitc(t, e.repo, "branch", "-q", "-D", "task/x")
		},
		"checked out nowhere": func(t *testing.T, e *cleanEnv) {
			t.Helper()
			gitc(t, e.repo, "worktree", "remove", "--force", e.wt)
		},
		"folder deleted": func(t *testing.T, e *cleanEnv) {
			t.Helper()
			if err := os.RemoveAll(e.wt); err != nil {
				t.Fatal(err)
			}
		},
		"folder made again without .git": func(t *testing.T, e *cleanEnv) {
			t.Helper()
			if err := os.RemoveAll(e.wt); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(e.wt, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"locked and deleted": func(t *testing.T, e *cleanEnv) {
			t.Helper()
			gitc(t, e.repo, "worktree", "lock", e.wt)
			if err := os.RemoveAll(e.wt); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := sitEnv(t)
			setup(t, e)
			if got := e.worktreeOf(t, e.repo, "x"); got != "" {
				t.Errorf("head.worktree = %q, want empty", got)
			}
		})
	}
}

// 160 AC3: the same answer from every worktree.
func TestSituationWorktreeFromAnywhere(t *testing.T) {
	e := sitEnv(t)
	other := filepath.Join(filepath.Dir(e.repo), "wt-other")
	gitc(t, e.repo, "worktree", "add", "-q", "--detach", other)
	for _, dir := range []string{e.repo, e.wt, other} {
		samePath(t, e.worktreeOf(t, dir, "x"), e.wt)
	}
}

// 160 AC4 to AC6: spec, run and evidence are the deciding record's own.
func TestSituationRecordEvidence(t *testing.T) {
	e := sitEnv(t)
	add := func(actor, stage, verdict string, extra ...string) {
		t.Helper()
		args := append([]string{"eval", "add", "x", "--stage", stage, "--verdict", verdict, "--sha", e.tip}, extra...)
		if r := e.as(t, actor, args...); r.code != 0 {
			t.Fatalf("eval add %s: %+v", stage, r)
		}
	}
	check := func(stage, status string, want map[string]any) {
		t.Helper()
		row := evalByStage(t, e.mustSit(t), stage)
		rec, _ := row["record"].(map[string]any)
		if row["status"] != status || rec == nil {
			t.Fatalf("%s = %v", stage, row)
		}
		for _, k := range []string{"spec", "run", "evidence"} {
			got, ok := rec[k]
			if w, has := want[k]; ok != has || !reflect.DeepEqual(got, w) {
				t.Errorf("%s %s = %v (present %t), want %v", stage, k, got, ok, w)
			}
		}
	}
	old := map[string]any{"spec": "A", "run": "r-1", "evidence": []any{"log:a", "log:b"}}
	add("tester", "tester", "pass", "--spec", "A", "--run", "r-1", "--evidence", "log:a", "--evidence", "log:b")
	add("implementer", "build", "done")
	check("tester", "pass", old)
	check("build", "pass", map[string]any{})

	add("tester", "tester", "fail", "--spec", "B", "--run", "r-2", "--evidence", "log:c")
	newer := map[string]any{"spec": "B", "run": "r-2", "evidence": []any{"log:c"}}
	check("tester", "fail", newer)

	commitIn(t, e.wt, "g.txt", "g\n")
	check("tester", "stale", newer)
	if s := evalByStage(t, e.mustSit(t), "code-review"); s["status"] != "missing" || s["record"] != nil {
		t.Errorf("code-review = %v", s)
	}
}
