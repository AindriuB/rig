package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/gitref"
)

// readsWorkflow has every gate that makes next read the store or a head.
const readsWorkflow = `{
  "name": "reads", "version": 1, "initial": "open", "onNewCommit": "open", "branch": "task/{slug}",
  "states": {
    "open": { "action": "verify" },
    "verified": { "action": "finish", "shaBound": true },
    "done": { "final": true }
  },
  "fields": { "depends": { "type": "tasks" } },
  "findings": { "severities": ["P1", "P2"] },
  "evals": { "acceptance": { "actors": ["acceptance"], "verdicts": ["pass", "fail"], "pass": ["pass"] } },
  "transitions": [
    { "from": "open", "to": "verified", "takes": "sha", "gates": [
      { "dependsIn": ["verified", "done"] }, { "noOpenFindings": { "severity": ["P1"] } }, { "evals": ["acceptance"] } ] },
    { "from": "verified", "to": "done", "gates": [{ "evals": ["acceptance"] }] }
  ]
}`

func readsEnv(t *testing.T) map[string]string {
	t.Helper()
	wf := filepath.Join(t.TempDir(), "reads.json")
	if err := os.WriteFile(wf, []byte(readsWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	return map[string]string{"RIG_WORKFLOW": wf, "RIG_ACTOR": "tester"}
}

// logWriter builds task logs with chosen ids and writes them with one
// git fast-import.
type logWriter struct {
	t    *testing.T
	opts store.Options
	refs []string
	logs []string
}

func newLogWriter(t *testing.T) *logWriter {
	t.Helper()
	return &logWriter{t: t, opts: store.Options{Now: tick(), Actor: "tester"}}
}

// add records a task in state with the fields and one open finding per severity.
func (w *logWriter) add(id, slug, state string, fields map[string]any, severities ...string) {
	w.t.Helper()
	e, err := w.opts.Created(store.NewTask{
		Slug: slug, Title: slug, Initial: state, Fields: fields,
		Workflow: store.WorkflowRef{Name: "reads", Version: 1},
	}, func(string) bool { return false })
	if err != nil {
		w.t.Fatal(err)
	}
	e.ID = id
	log := []store.Event{e}
	for _, s := range severities {
		f, err := store.NewEvent(store.KindFinding, store.FindingData{Severity: s, Summary: "x"})
		if err != nil {
			w.t.Fatal(err)
		}
		stamped, err := w.opts.Stamp(log, []store.Event{f})
		if err != nil {
			w.t.Fatal(err)
		}
		log = append(log, stamped...)
	}
	var b strings.Builder
	for _, ev := range log {
		line, err := json.Marshal(ev)
		if err != nil {
			w.t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	w.raw(id, b.String())
}

// raw writes body as the log of the task ref id, readable or not.
func (w *logWriter) raw(id, body string) {
	w.refs = append(w.refs, gitref.TasksPrefix+id)
	w.logs = append(w.logs, body)
}

func (w *logWriter) write(repo string) {
	w.t.Helper()
	var stream bytes.Buffer
	for i, ref := range w.refs {
		fmt.Fprintf(&stream, "blob\nmark :%d\ndata %d\n%s\n", i+1, len(w.logs[i]), w.logs[i])
		fmt.Fprintf(&stream, "commit %s\ncommitter rig <rig@localhost> %d +0000\ndata 3\nlog\nM 100644 :%d %s\n\n",
			ref, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), i+1, gitref.LogFile)
	}
	cmd := exec.CommandContext(context.Background(), "git", "-C", repo, "fast-import", "--quiet")
	cmd.Stdin = &stream
	if out, err := cmd.CombinedOutput(); err != nil {
		w.t.Fatalf("fast-import: %v\n%s", err, out)
	}
}

// readsID is a fixed task id ending in n.
func readsID(n int) string { return fmt.Sprintf("01AAAAAAAAAAAAAAAAAAAA%04d", n) }

// rigNext runs `rig next --json` and returns the decoded output and the result.
func rigNext(t *testing.T, repo string, env map[string]string) (nextOut, result) {
	t.Helper()
	r := rig(t, repo, nil, env, "next", "--json")
	var got nextOut
	if err := json.Unmarshal([]byte(r.out), &got); r.code != 0 || err != nil {
		t.Fatalf("next: %v %+v", err, r)
	}
	return got, r
}

// gateMessage is the message of gate on the task's move to verified.
func gateMessage(t *testing.T, out nextOut, slug, gate string) string {
	t.Helper()
	for _, it := range out.Items {
		if it.Slug != slug {
			continue
		}
		for _, g := range find(t, it.Transitions, "verified").Gates {
			if g.Gate == gate {
				return g.Message
			}
		}
	}
	t.Fatalf("no %s gate for %s in %+v", gate, slug, out)
	return ""
}

// AC1: the whole command, branch heads included.
func TestNextProcessCount(t *testing.T) {
	isolate(t)
	env := readsEnv(t)
	runs := func(n int) []string {
		repo, _ := newRepo(t)
		w := newLogWriter(t)
		w.add(readsID(0), "base", "verified", nil)
		gitc(t, repo, "branch", "task/base")
		for i := 1; i < n; i++ {
			slug := fmt.Sprintf("s%d", i)
			w.add(readsID(i), slug, "open", map[string]any{"depends": []any{"base"}}, "P1")
			if i%2 == 0 {
				gitc(t, repo, "branch", "task/"+slug)
			}
		}
		w.write(repo)
		out, _ := rigNext(t, repo, env)
		if len(out.Items) != n {
			t.Fatalf("%d items, want %d", len(out.Items), n)
		}
		for _, gate := range []string{"dependsIn", "noOpenFindings", "evals"} {
			gateMessage(t, out, "s2", gate)
		}
		return gitRuns(t, repo, env, "next", "--json")
	}
	few, many := runs(5), runs(50)
	if len(few) != len(many) {
		t.Fatalf("5 open tasks start %d git processes, 50 start %d:\n%q", len(few), len(many), few)
	}
}

// AC2: the same bytes as reading the store and the head for each task.
func TestNextSameAsPerTaskReads(t *testing.T) {
	isolate(t)
	env := readsEnv(t)
	repo, _ := newRepo(t)
	w := newLogWriter(t)
	w.add(readsID(1), "moved", "open", nil)
	w.add(readsID(2), "found", "open", nil, "P1", "P2")
	w.add(readsID(3), "nobranch", "verified", nil)
	w.add(readsID(4), "waits", "open", map[string]any{"depends": []any{"moved", "nobranch"}})
	w.add(readsID(5), "broken", "open", map[string]any{"depends": []any{readsID(9)}})
	w.add(readsID(6), "closed", "done", nil)
	w.raw(readsID(9), "not a log\n")
	w.write(repo)

	// moved is bound to its branch's head, then the branch moves on.
	gitc(t, repo, "branch", "task/moved")
	head := gitc(t, repo, "rev-parse", "task/moved")
	rigOK(t, repo, env, "eval", "add", "moved", "--stage", "acceptance", "--verdict", "pass", "--sha", head, "--actor", "acceptance")
	rigOK(t, repo, env, "task", "move", "moved", "verified", "--sha", head)
	gitc(t, repo, "switch", "-q", "task/moved")
	commitIn(t, repo, "more.txt", "x\n")
	gitc(t, repo, "switch", "-q", "main")
	gitc(t, repo, "branch", "task/found")

	got := rig(t, repo, nil, env, "next", "--json")
	const damaged = "rig: refs/rig/tasks/01AAAAAAAAAAAAAAAAAAAA0009 cannot be read; it is left out\n"
	if got.code != 0 || got.errOut != damaged {
		t.Fatalf("next: %+v", got)
	}
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &errOut, cwd: repo, getenv: func(k string) string { return env[k] }}
	wk, err := a.openWork(ctx, "", true)
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := wk.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	old, err := wk.nextItems(ctx, nextReads{tasks: tasks, task: wk.st.Task, findings: wk.st.Findings, head: wk.head}, "")
	if err != nil {
		t.Fatal(err)
	}
	if a.printJSON(old) != 0 || out.String() != got.out {
		t.Fatalf("per-task reads:\n%s\nnext:\n%s", out.String(), got.out)
	}
	// The comparison covers a moved head and every kind of gate.
	for _, want := range []string{`moved is open`, `open finding(s)`, `newest record is at`, `cannot be read`, `branch does not exist`} {
		if !strings.Contains(got.out, want) {
			t.Errorf("output lacks %q:\n%s", want, got.out)
		}
	}
}

func rigOK(t *testing.T, repo string, env map[string]string, args ...string) {
	t.Helper()
	if r := rig(t, repo, nil, env, args...); r.code != 0 {
		t.Fatalf("%v: %+v", args, r)
	}
}

// AC3: the messages are those of the per-task reads.
func TestNextDependencyMessages(t *testing.T) {
	isolate(t)
	env := readsEnv(t)
	repo, _ := newRepo(t)
	w := newLogWriter(t)
	w.add(readsID(1), "twin", "open", nil)
	w.add(readsID(2), "twin", "open", nil)
	w.raw(readsID(3), "not a log\n")
	for i, c := range []struct{ slug, dep string }{
		{"on-missing", "nope"}, {"on-twin", "twin"}, {"on-damaged", readsID(3)},
	} {
		w.add(readsID(4+i), c.slug, "open", map[string]any{"depends": []any{c.dep}})
	}
	w.write(repo)

	out, _ := rigNext(t, repo, env)
	for slug, want := range map[string]string{
		"on-missing": `dependency nope: task "nope": not found`,
		"on-twin":    `dependency twin: "twin" is ambiguous: matches 01AAAAAAAAAAAAAAAAAAAA0002, 01AAAAAAAAAAAAAAAAAAAA0001`,
		"on-damaged": `dependency 01AAAAAAAAAAAAAAAAAAAA0003: refs/rig/tasks/01AAAAAAAAAAAAAAAAAAAA0003 cannot be read`,
	} {
		if got := gateMessage(t, out, slug, "dependsIn"); got != want {
			t.Errorf("%s:\n got %s\nwant %s", slug, got, want)
		}
	}
}
