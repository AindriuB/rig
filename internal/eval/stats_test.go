package eval

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

const statsFlow = `{
  "name": "stats", "version": 1, "initial": "open",
  "states": {"open": {}},
  "fields": {"ac": {"type": "list"}, "rev": {"type": "string"}},
  "evals": {
    "build": {"actors": ["a"], "verdicts": ["done", "failed", "blocked"], "pass": ["done"]},
    "review": {"actors": ["a"], "verdicts": ["clean", "changes", "blocked"], "pass": ["clean"]},
    "test": {"actors": ["a"], "verdicts": ["pass", "fail", "blocked"], "pass": ["pass"],
             "failSkips": ["no-runner"], "specField": "rev"},
    "met": {"actors": ["a"], "verdicts": ["met", "unmet"], "pass": ["met"], "criteria": true},
    "bound": {"actors": ["a"], "verdicts": ["met", "unmet"], "pass": ["met"], "criteriaField": "ac"}
  },
  "transitions": []
}`

const (
	sha1 = "1111111111111111111111111111111111111111"
	sha2 = "2222222222222222222222222222222222222222"
)

var statsDay = time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)

func statsWorkflow(t *testing.T) *workflow.Workflow {
	t.Helper()
	w, err := workflow.Parse([]byte(statsFlow))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// rec is a record at sha1, made on statsDay.
func rec(stage, verdict string, edit ...func(*store.Eval)) store.Eval {
	var e store.Eval
	e.Stage, e.Verdict, e.Sha, e.Created = stage, verdict, sha1, statsDay
	for _, f := range edit {
		f(&e)
	}
	return e
}

func at(sha string) func(*store.Eval) { return func(e *store.Eval) { e.Sha = sha } }

func day(n int) func(*store.Eval) {
	return func(e *store.Eval) { e.Created = statsDay.AddDate(0, 0, n) }
}

func criteria(kv map[string]string) func(*store.Eval) {
	return func(e *store.Eval) { e.Criteria = kv }
}

func tasksOf(logs ...[]store.Eval) []store.Task {
	out := make([]store.Task, len(logs))
	for i, l := range logs {
		out[i].Evals = l
	}
	return out
}

func stageOf(t *testing.T, s Statistics, name string) StageStats {
	t.Helper()
	for _, st := range s.Stages {
		if st.Stage == name {
			return st
		}
	}
	t.Fatalf("no stage %s in %+v", name, s.Stages)
	return StageStats{}
}

// want checks a stage's counts.
func want(t *testing.T, s Statistics, name string, records, tasks, rejected, ignored int, hadPassed map[string]int) {
	t.Helper()
	if hadPassed == nil {
		hadPassed = map[string]int{}
	}
	got := stageOf(t, s, name)
	w := StageStats{Stage: name, Records: records, Tasks: tasks, Rejected: rejected, Ignored: ignored, HadPassed: hadPassed}
	if !reflect.DeepEqual(got, w) {
		t.Errorf("%s = %+v, want %+v", name, got, w)
	}
}

func TestStatsRules(t *testing.T) {
	wf := statsWorkflow(t)
	run := func(recs ...store.Eval) Statistics { return Stats(wf, tasksOf(recs), nil, nil) }

	t.Run("a verdict outside pass rejects", func(t *testing.T) {
		want(t, run(rec("review", "changes")), "review", 1, 1, 1, 0, nil)
	})
	t.Run("two rejections at one commit are one", func(t *testing.T) {
		want(t, run(rec("review", "changes"), rec("review", "changes")), "review", 2, 1, 1, 0, nil)
	})
	t.Run("rejections at two commits are two", func(t *testing.T) {
		want(t, run(rec("review", "changes"), rec("review", "changes", at(sha2))), "review", 2, 1, 2, 0, nil)
	})
	t.Run("a later pass keeps the rejection", func(t *testing.T) {
		want(t, run(rec("review", "changes"), rec("review", "clean")), "review", 2, 1, 1, 0, nil)
	})
	t.Run("two stages rejecting one commit count one each", func(t *testing.T) {
		s := run(rec("review", "changes"), rec("test", "fail"))
		want(t, s, "review", 1, 1, 1, 0, nil)
		want(t, s, "test", 1, 1, 1, 0, nil)
	})
	t.Run("an earlier pass had passed", func(t *testing.T) {
		s := run(rec("build", "done"), rec("test", "pass"), rec("review", "changes"))
		want(t, s, "review", 1, 1, 1, 0, map[string]int{"build": 1, "test": 1})
	})
	t.Run("a pass written after the rejection is not counted", func(t *testing.T) {
		want(t, run(rec("review", "changes"), rec("test", "pass")), "review", 1, 1, 1, 0, nil)
	})
	t.Run("the reference is the first rejection", func(t *testing.T) {
		s := run(rec("review", "changes"), rec("test", "pass"), rec("review", "changes"))
		want(t, s, "review", 2, 1, 1, 0, nil)
	})
	t.Run("a stage that passed and then rejected had not passed", func(t *testing.T) {
		s := run(rec("test", "pass"), rec("test", "fail"), rec("review", "changes"))
		want(t, s, "review", 1, 1, 1, 0, nil)
	})
	t.Run("the newest record before the reference decides", func(t *testing.T) {
		s := run(rec("test", "fail"), rec("test", "pass"), rec("review", "changes"))
		want(t, s, "review", 1, 1, 1, 0, map[string]int{"test": 1})
	})
	t.Run("only the same commit counts", func(t *testing.T) {
		s := run(rec("test", "pass", at(sha2)), rec("review", "changes"))
		want(t, s, "review", 1, 1, 1, 0, nil)
	})

	// Records that do not satisfy the gate on their own.
	for name, c := range map[string]struct {
		rec      store.Eval
		passes   bool
		rejected int
	}{
		"a pass with a failSkips reason is neither": {rec: rec("test", "pass", func(e *store.Eval) {
			e.Skips = []store.Skip{{Reason: "no-runner", Count: 1}}
		})},
		"a pass with an undispositioned flake is neither": {rec: rec("test", "pass", func(e *store.Eval) {
			e.Flakes = []store.Flake{{Test: "TestA"}}
		})},
		"specField is not compared":               {rec: rec("test", "pass"), passes: true},
		"criteria stage without criteria":         {rec: rec("met", "met")},
		"criteria stage with a failing criterion": {rec: rec("met", "met", criteria(map[string]string{"A": "unmet"}))},
		"criteria stage with passing criteria":    {rec: rec("met", "met", criteria(map[string]string{"A": "met"})), passes: true},
		"criteriaField stage without criteria":    {rec: rec("bound", "met")},
		"criteriaField stage with a failing one":  {rec: rec("bound", "met", criteria(map[string]string{"A": "met", "B": "unmet"}))},
		"criteriaField IDs are not compared":      {rec: rec("bound", "met", criteria(map[string]string{"Z": "met"})), passes: true},
		"a failing verdict with criteria rejects": {rec: rec("bound", "unmet", criteria(map[string]string{"A": "met"})), rejected: 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := run(c.rec, rec("review", "changes"))
			var had map[string]int
			if c.passes {
				had = map[string]int{c.rec.Stage: 1}
			}
			want(t, s, "review", 1, 1, 1, 0, had)
			want(t, s, c.rec.Stage, 1, 1, c.rejected, 0, nil)
		})
	}

	t.Run("declared stages are listed by name", func(t *testing.T) {
		b, err := json.Marshal(run())
		if err != nil {
			t.Fatal(err)
		}
		zero := `,"records":0,"tasks":0,"rejected":0,"ignored":0,"hadPassed":{}}`
		w := `{"since":null,"stages":[{"stage":"bound"` + zero + `,{"stage":"build"` + zero +
			`,{"stage":"met"` + zero + `,{"stage":"review"` + zero + `,{"stage":"test"` + zero + `],"undeclared":{}}`
		if string(b) != w {
			t.Errorf("got %s\nwant %s", b, w)
		}
	})
	t.Run("no evals is an empty list", func(t *testing.T) {
		b, err := json.Marshal(Stats(&workflow.Workflow{}, nil, nil, nil))
		if err != nil || string(b) != `{"since":null,"stages":[],"undeclared":{}}` {
			t.Errorf("got %s, %v", b, err)
		}
	})
}

func TestStatsTwoTasks(t *testing.T) {
	log := []store.Eval{rec("test", "pass"), rec("review", "changes")}
	s := Stats(statsWorkflow(t), tasksOf(log, log, nil), nil, nil)
	want(t, s, "review", 2, 2, 2, 0, map[string]int{"test": 2})
	want(t, s, "test", 2, 2, 0, 0, nil)
}

func TestStatsSince(t *testing.T) {
	wf := statsWorkflow(t)
	since := statsDay.In(time.FixedZone("x", 3600))
	run := func(recs ...store.Eval) Statistics { return Stats(wf, tasksOf(recs), &since, []string{"blocked"}) }

	t.Run("an earlier pass still had passed", func(t *testing.T) {
		s := run(rec("test", "pass", day(-1)), rec("review", "changes"))
		want(t, s, "review", 1, 1, 1, 0, map[string]int{"test": 1})
		want(t, s, "test", 0, 0, 0, 0, nil)
		if s.Since == nil || *s.Since != "2026-03-10T00:00:00Z" {
			t.Errorf("since = %v", s.Since)
		}
	})
	t.Run("a commit first rejected before is not counted", func(t *testing.T) {
		s := run(rec("review", "changes", day(-1)), rec("review", "changes", day(1)))
		want(t, s, "review", 1, 1, 0, 0, nil)
	})
	t.Run("ignored and undeclared are limited too", func(t *testing.T) {
		s := run(rec("review", "blocked", day(-1)), rec("gone", "no", day(-1)),
			rec("review", "blocked"), rec("gone", "no", day(1)))
		want(t, s, "review", 0, 0, 0, 1, nil)
		if !reflect.DeepEqual(s.Undeclared, map[string]int{"gone": 1}) {
			t.Errorf("undeclared = %v", s.Undeclared)
		}
	})
}

func TestStatsIgnore(t *testing.T) {
	wf := statsWorkflow(t)

	t.Run("ignored records give neither a rejection nor a pass", func(t *testing.T) {
		s := Stats(wf, tasksOf([]store.Eval{rec("test", "blocked"), rec("review", "changes")}), nil, []string{"blocked"})
		want(t, s, "test", 0, 0, 0, 1, nil)
		want(t, s, "review", 1, 1, 1, 0, nil)
	})
	t.Run("an ignored record does not hide an earlier pass", func(t *testing.T) {
		s := Stats(wf, tasksOf([]store.Eval{rec("test", "pass"), rec("test", "blocked"), rec("review", "changes")}), nil, []string{"blocked"})
		want(t, s, "review", 1, 1, 1, 0, map[string]int{"test": 1})
	})
	t.Run("an ignored record is never a reference", func(t *testing.T) {
		s := Stats(wf, tasksOf([]store.Eval{rec("review", "blocked"), rec("test", "pass"), rec("review", "changes")}), nil, []string{"blocked"})
		want(t, s, "review", 1, 1, 1, 1, map[string]int{"test": 1})
	})
	t.Run("several verdicts, one of them undeclared by every stage", func(t *testing.T) {
		s := Stats(wf, tasksOf([]store.Eval{rec("test", "blocked"), rec("review", "changes")}), nil, []string{"changes", "blocked", "never"})
		want(t, s, "test", 0, 0, 0, 1, nil)
		want(t, s, "review", 0, 0, 0, 1, nil)
		if len(s.Undeclared) != 0 {
			t.Errorf("undeclared = %v", s.Undeclared)
		}
	})
}

func TestStatsUndeclared(t *testing.T) {
	s := Stats(statsWorkflow(t), tasksOf([]store.Eval{
		rec("test", "pass"),
		rec("test", "flaky"), // a removed verdict
		rec("gone", "fail"),  // a removed stage
		rec("gone", "blocked"),
		rec("review", "changes"),
	}), nil, []string{"blocked"})
	want(t, s, "test", 1, 1, 0, 0, nil)
	want(t, s, "review", 1, 1, 1, 0, map[string]int{"test": 1})
	if !reflect.DeepEqual(s.Undeclared, map[string]int{"test": 1, "gone": 2}) {
		t.Errorf("undeclared = %v", s.Undeclared)
	}
	if len(s.Stages) != 5 {
		t.Errorf("stages = %+v", s.Stages)
	}
}
