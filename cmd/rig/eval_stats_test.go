package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const statsCmdFlow = `{
  "name": "stats", "version": 1, "initial": "open",
  "states": {"open": {}, "merged": {"final": true}, "done": {"final": true, "drop": true}},
  "evals": {
    "build": {"actors": ["a"], "verdicts": ["done", "blocked"], "pass": ["done"]},
    "review": {"actors": ["a"], "verdicts": ["clean", "changes"], "pass": ["clean"]},
    "idle": {"actors": ["a"], "verdicts": ["ok"], "pass": ["ok"]}
  },
  "transitions": [
    {"from": "open", "to": "merged", "gates": [{"command": ["sh", "-c", "exit 1"]}]},
    {"from": "*", "to": "done", "takes": "reason"}
  ]
}`

// statsEnv is a repository with tasks x and y under statsCmdFlow; y is final.
func statsEnv(t *testing.T) *cleanEnv {
	t.Helper()
	flow := filepath.Join(t.TempDir(), "stats.json")
	if err := os.WriteFile(flow, []byte(statsCmdFlow), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newCleanEnv(t, flow, false, false)
	e.mustRig(t, "task", "new", "--slug", "y", "--title", "Y")
	for _, task := range []string{"x", "y"} {
		for _, v := range [][]string{{"build", "done"}, {"build", "blocked"}, {"review", "changes"}} {
			e.mustRig(t, "eval", "add", task, "--stage", v[0], "--verdict", v[1], "--sha", e.tip, "--actor", "a")
		}
	}
	e.mustRig(t, "task", "drop", "y", "--reason", "no")
	return e
}

// statsDoc runs eval stats --json and decodes it.
func statsDoc(t *testing.T, e *cleanEnv, args ...string) map[string]any {
	t.Helper()
	r := e.rig(t, append([]string{"eval", "stats", "--json"}, args...)...)
	var d map[string]any
	if r.code != 0 || r.errOut != "" || json.Unmarshal([]byte(r.out), &d) != nil {
		t.Fatalf("eval stats: %+v", r)
	}
	return d
}

func TestEvalStatsOutput(t *testing.T) {
	e := statsEnv(t)
	r := e.rig(t, "eval", "stats")
	want := "stage   records  tasks  ignored  rejected  had passed\n" +
		"build         4      2        0         2  -\n" +
		"idle          0      0        0         0  -\n" +
		"review        2      2        0         2  -\n"
	if r.code != 0 || r.out != want || r.errOut != "" {
		t.Errorf("text: %+v\nwant:\n%s", r, want)
	}
	// Ignoring blocked leaves build's pass as the newest record.
	r = e.rig(t, "eval", "stats", "--ignore", "blocked")
	want = "stage   records  tasks  ignored  rejected  had passed\n" +
		"build         2      2        2         0  -\n" +
		"idle          0      0        0         0  -\n" +
		"review        2      2        0         2  build 2\n"
	if r.code != 0 || r.out != want {
		t.Errorf("ignored text: %+v\nwant:\n%s", r, want)
	}
	stage := func(name string, records, tasks, rejected, ignored float64, had map[string]any) map[string]any {
		return map[string]any{"stage": name, "records": records, "tasks": tasks, "rejected": rejected, "ignored": ignored, "hadPassed": had}
	}
	d := statsDoc(t, e, "--ignore=blocked")
	wantDoc := map[string]any{"since": nil, "undeclared": map[string]any{}, "stages": []any{
		stage("build", 2, 2, 0, 2, map[string]any{}),
		stage("idle", 0, 0, 0, 0, map[string]any{}),
		stage("review", 2, 2, 2, 0, map[string]any{"build": 2.0}),
	}}
	if !reflect.DeepEqual(d, wantDoc) {
		t.Errorf("json = %v", d)
	}

	// A workflow without the removed stages: they are undeclared only.
	smaller := filepath.Join(t.TempDir(), "smaller.json")
	body := `{"name": "stats", "version": 2, "initial": "open", "states": {"open": {}, "done": {"final": true}},
		"transitions": [{"from": "open", "to": "done"}]}`
	if err := os.WriteFile(smaller, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	e.env["RIG_WORKFLOW"] = smaller
	r = e.rig(t, "eval", "stats")
	want = "the workflow declares no eval stages\nundeclared: build 4, review 2\n"
	if r.code != 0 || r.out != want {
		t.Errorf("no evals: %+v", r)
	}
	if st, ok := statsDoc(t, e)["stages"].([]any); !ok || len(st) != 0 {
		t.Errorf("stages = %v", st)
	}
}

func TestEvalStatsUsage(t *testing.T) {
	e := statsEnv(t)
	for _, c := range []struct{ since, want string }{
		{"2026-01-02", "2026-01-02T00:00:00Z"},
		{"2026-01-02T03:04:05+01:00", "2026-01-02T02:04:05Z"},
	} {
		if d := statsDoc(t, e, "--since", c.since); d["since"] != c.want {
			t.Errorf("--since %s: since = %v", c.since, d["since"])
		}
	}
	// Records are made now, so a later --since counts none.
	st, _ := statsDoc(t, e, "--since=2999-01-01")["stages"].([]any)
	if first, _ := st[0].(map[string]any); first["records"] != 0.0 {
		t.Errorf("future --since: %v", st)
	}
	d := statsDoc(t, e, "--ignore", "blocked", "--ignore", "changes")
	st, _ = d["stages"].([]any)
	for i, n := range []float64{2, 0, 2} {
		if s, _ := st[i].(map[string]any); s["ignored"] != n {
			t.Errorf("repeated --ignore: %v", s)
		}
	}
	for name, args := range map[string][]string{
		"malformed since": {"--since", "yesterday"},
		"since no zone":   {"--since", "2026-01-02T03:04:05"},
		"empty since":     {"--since="},
		"since no value":  {"--since"},
		"blank ignore":    {"--ignore", " "},
		"ignore no value": {"--ignore"},
		"positional":      {"x"},
		"unknown flag":    {"--stage", "build"},
	} {
		r := e.rig(t, append([]string{"eval", "stats", "--json"}, args...)...)
		if r.code != 2 || evalErr(t, r)["code"] != "usage" {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// filesUnder is every file under dir and its content.
func filesUnder(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The fake forge is nil, so any call to it fails the test.
func TestEvalStatsWritesNothing(t *testing.T) {
	e := statsEnv(t)
	before := filesUnder(t, e.repo)
	statsDoc(t, e)
	if r := e.rig(t, "eval", "stats"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if after := filesUnder(t, e.repo); !reflect.DeepEqual(before, after) {
		t.Error("eval stats changed the repository")
	}
}

func TestEvalStatsDamagedLog(t *testing.T) {
	e := statsEnv(t)
	// A task ref whose commit holds no log.
	bad := filepath.Join(e.repo, ".git", "refs", "rig", "tasks", "BROKEN")
	if err := os.WriteFile(bad, []byte(e.tip+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := e.rig(t, "eval", "stats")
	if r.code != 0 || !strings.Contains(r.errOut, "refs/rig/tasks/BROKEN") || !strings.Contains(r.out, "review        2") {
		t.Errorf("%+v", r)
	}
}
