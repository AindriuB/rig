package main

import (
	"strings"
	"testing"
)

// graphEnv has tasks a, b (depends a) and c (depends a, b).
func graphEnv(t *testing.T) *taskEnv {
	t.Helper()
	e := newTaskEnv(t)
	a := e.newTask("a")["short"].(string)
	b := e.newTask("b")["short"].(string)
	e.newTask("c")
	e.setUnderneath("b", "depends", []string{a})
	e.setUnderneath("c", "depends", []string{a, b})
	return e
}

func TestTaskGraphText(t *testing.T) {
	e := graphEnv(t)
	r := e.rig("task", "graph")
	lines := strings.Split(strings.TrimRight(r.out, "\n"), "\n")
	if r.code != 0 || len(lines) != 4 ||
		!strings.HasPrefix(lines[0], "a (") || !strings.HasSuffix(lines[0], "  open") ||
		!strings.HasPrefix(lines[1], "  b (") || !strings.HasPrefix(lines[2], "    c (") ||
		!strings.HasPrefix(lines[3], "  c (") || !strings.HasSuffix(lines[3], "  (above)") {
		t.Fatalf("text: %+v", r)
	}
}

func TestTaskGraphMissing(t *testing.T) {
	e := newTaskEnv(t)
	e.newTask("a")
	e.setUnderneath("a", "depends", []string{"99-nope"})
	for format, want := range map[string]string{
		"text":    "missing: a depends on 99-nope\n",
		"mermaid": `:::missing`,
		"dot":     `style=dashed`,
	} {
		r := e.rig("task", "graph", "--format", format)
		if r.code != 1 || !strings.Contains(r.out, want) {
			t.Errorf("%s: %+v", format, r)
		}
	}
}

func TestTaskGraphCycle(t *testing.T) {
	e := newTaskEnv(t)
	x := e.newTask("x")["short"].(string)
	y := e.newTask("y")["short"].(string)
	e.setUnderneath("x", "depends", []string{y})
	e.setUnderneath("y", "depends", []string{x})
	r := e.rig("task", "graph")
	if r.code != 1 || !strings.Contains(r.out, "cycle: x -> y -> x\n") {
		t.Errorf("text: %+v", r)
	}
	if r := e.rig("task", "graph", "--format", "mermaid"); r.code != 1 || strings.Count(r.out, ":::cycle") != 2 {
		t.Errorf("mermaid: %+v", r)
	}
	if r := e.rig("task", "graph", "--format", "dot"); r.code != 1 || strings.Count(r.out, "color=red") != 2 {
		t.Errorf("dot: %+v", r)
	}
}

func TestTaskGraphFinalTasks(t *testing.T) {
	e := newTaskEnv(t)
	e.newTask("dep", "--field", "owner=o")
	e.newTask("lone", "--field", "owner=o")
	e.newTask("open")
	e.rig("task", "move", "dep", "done")
	e.rig("task", "move", "lone", "done")
	e.setUnderneath("open", "depends", []string{"dep"})
	r := e.rig("task", "graph")
	if r.code != 0 || !strings.Contains(r.out, "dep (") || !strings.Contains(r.out, "  done") || strings.Contains(r.out, "lone") {
		t.Errorf("default: %+v", r)
	}
	if r := e.rig("task", "graph", "--all"); r.code != 0 || !strings.Contains(r.out, "lone") {
		t.Errorf("--all: %+v", r)
	}
}

func TestTaskGraphUsage(t *testing.T) {
	e := newTaskEnv(t)
	for _, args := range [][]string{{"--format", "json"}, {"--json"}, {"--format", "markdown"}, {"extra"}} {
		r := e.rig(append([]string{"task", "graph"}, args...)...)
		if r.code != 2 || !strings.Contains(r.errOut, "usage: rig task graph") {
			t.Errorf("%v: %+v", args, r)
		}
	}
}
