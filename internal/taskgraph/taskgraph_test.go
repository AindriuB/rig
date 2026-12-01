package taskgraph

import (
	"strings"
	"testing"
)

func task(slug, state string, final bool, refs ...string) Task {
	return Task{ID: "id-" + slug, Short: "t-" + slug, Slug: slug, State: state, Final: final, Refs: refs}
}

func abc() []Task {
	return []Task{task("c", "open", false, "a", "b"), task("a", "open", false), task("b", "open", false, "a")}
}

func TestTextNestsAndMarksRepeats(t *testing.T) {
	g := Build(abc(), false)
	want := "a (t-a)  open\n  b (t-b)  open\n    c (t-c)  open\n  c (t-c)  (above)\n"
	if got := g.Text(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if g.Problems() {
		t.Error("unexpected problems")
	}
}

func TestMissing(t *testing.T) {
	g := Build([]Task{task("a", "open", false, "99-nope")}, false)
	if !g.Problems() || len(g.Missing) != 1 {
		t.Fatalf("missing = %v", g.Missing)
	}
	if got := g.Text(); !strings.Contains(got, "missing: a depends on 99-nope\n") {
		t.Errorf("text = %q", got)
	}
	if !strings.Contains(g.Mermaid(), `m0["99-nope"]:::missing`) {
		t.Errorf("mermaid = %s", g.Mermaid())
	}
	if !strings.Contains(g.Dot(), `m0 [label="99-nope", style=dashed];`) {
		t.Errorf("dot = %s", g.Dot())
	}
}

func TestCycle(t *testing.T) {
	g := Build([]Task{task("y", "open", false, "x"), task("x", "open", false, "y")}, false)
	if !g.Problems() || len(g.Cycles) != 1 {
		t.Fatalf("cycles = %v", g.Cycles)
	}
	text := g.Text()
	if !strings.Contains(text, "cycle: x -> y -> x\n") || !strings.Contains(text, "x (t-x)  open") || !strings.Contains(text, "y (t-y)  open") {
		t.Errorf("text = %q", text)
	}
	if strings.Count(g.Mermaid(), ":::cycle") != 2 || strings.Count(g.Dot(), "color=red") != 2 {
		t.Errorf("cycle marks missing:\n%s\n%s", g.Mermaid(), g.Dot())
	}
}

func TestSelfCycle(t *testing.T) {
	g := Build([]Task{task("x", "open", false, "x")}, false)
	if len(g.Cycles) != 1 || len(g.Cycles[0]) != 2 {
		t.Errorf("cycles = %v", g.Cycles)
	}
}

func TestResolvesIDShortAndSlug(t *testing.T) {
	g := Build([]Task{task("a", "open", false), task("b", "open", false, "id-a"), task("c", "open", false, "t-a")}, false)
	if len(g.Missing) != 0 || len(g.Nodes[0].Dependents) != 2 {
		t.Errorf("graph = %+v", g)
	}
}

func TestFinalTasks(t *testing.T) {
	tasks := []Task{task("done", "merged", true), task("open", "open", false, "done"), task("old", "merged", true)}
	g := Build(tasks, false)
	if len(g.Nodes) != 2 || g.Nodes[0].Slug != "done" || g.Nodes[0].State != "merged" {
		t.Errorf("nodes = %+v", g.Nodes)
	}
	if got := len(Build(tasks, true).Nodes); got != 3 {
		t.Errorf("all: %d nodes", got)
	}
}

func TestMermaidGolden(t *testing.T) {
	want := `flowchart TD
  n0["a<br/>open"]
  n1["b<br/>open"]
  n2["c<br/>open"]
  n0 --> n1
  n0 --> n2
  n1 --> n2
  classDef missing stroke-dasharray: 5 5
  classDef cycle stroke:#f00,stroke-width:2px
`
	if got := Build(abc(), false).Mermaid(); got != want {
		t.Errorf("got\n%s", got)
	}
}

func TestDotGolden(t *testing.T) {
	want := `digraph tasks {
  n0 [label="a\nopen"];
  n1 [label="b\nopen"];
  n2 [label="c\nopen"];
  n0 -> n1;
  n0 -> n2;
  n1 -> n2;
}
`
	if got := Build(abc(), false).Dot(); got != want {
		t.Errorf("got\n%s", got)
	}
}

func TestEscapes(t *testing.T) {
	g := Build([]Task{task("a", "open", false, "\"]\n{")}, false)
	m := g.Mermaid()
	if !strings.Contains(m, `m0["#quot;#93;<br/>#123;"]:::missing`) {
		t.Errorf("mermaid = %s", m)
	}
	d := g.Dot()
	if !strings.Contains(d, `m0 [label="\"]\n{", style=dashed];`) {
		t.Errorf("dot = %s", d)
	}
}

func TestRefsOf(t *testing.T) {
	if r, err := RefsOf([]any{"a", "b"}); err != nil || len(r) != 2 {
		t.Errorf("%v %v", r, err)
	}
	if _, err := RefsOf([]any{1}); err == nil {
		t.Error("want error for a non-string")
	}
	if _, err := RefsOf("a"); err == nil {
		t.Error("want error for a string")
	}
}

func TestFinalChainHasNoFalseCycle(t *testing.T) {
	tasks := []Task{task("base", "merged", true), task("dep", "merged", true, "base"), task("open", "open", false, "dep")}
	g := Build(tasks, false)
	if len(g.Cycles) != 0 || len(g.Nodes) != 2 || len(g.Nodes[0].Deps) != 0 {
		t.Errorf("graph = %+v", g)
	}
}

func TestResolvesExternalKeyAndUlidCase(t *testing.T) {
	b := task("b", "open", false)
	b.ExternalKey = "ENG-12"
	c := task("c", "open", false, "eng-12")
	d := task("d", "open", false, "ID-B")
	g := Build([]Task{b, c, d}, false)
	if len(g.Missing) != 0 || len(g.Nodes[0].Dependents) != 2 {
		t.Errorf("graph = %+v", g)
	}
}

func TestAmbiguousRefIsMissing(t *testing.T) {
	x1, x2 := task("x", "open", false), task("x", "open", false)
	x2.ID = "id-x2"
	g := Build([]Task{x1, x2, task("c", "open", false, "x")}, false)
	if len(g.Missing) != 1 {
		t.Errorf("missing = %+v", g.Missing)
	}
}
