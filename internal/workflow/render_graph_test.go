package workflow

import (
	"strings"
	"testing"
)

// chainWF builds a workflow from "a>b" edge specs; "*>x" is a star source.
func chainWF(t *testing.T, edges ...string) *Workflow {
	t.Helper()
	states, trs := map[string]bool{}, []string{}
	var names []string
	add := func(n string) {
		if n != "*" && n != "$previous" && !states[n] {
			states[n] = true
			names = append(names, n)
		}
	}
	for _, e := range edges {
		f, to, _ := strings.Cut(e, ">")
		add(f)
		add(to)
		trs = append(trs, `{"from":"`+f+`","to":"`+to+`"}`)
	}
	var sb []string
	for _, n := range names {
		sb = append(sb, `"`+n+`":{"action":"do"}`)
	}
	return treeWF(t, strings.Join(sb, ","), strings.Join(trs, ","))
}

func graphOf(t *testing.T, w *Workflow) string {
	t.Helper()
	out := RenderGraph(w)
	if !strings.HasSuffix(out, "\n") || strings.HasSuffix(out, "\n\n") {
		t.Errorf("output must end in exactly one newline: %q", out)
	}
	if RenderGraph(w) != out {
		t.Error("not deterministic")
	}
	return out
}

func TestRenderGraphGoldens(t *testing.T) {
	for _, name := range []string{"kit-loop", "minimal", "pr-gated"} {
		checkGolden(t, "graph-"+name, graphOf(t, templateWF(t, name)))
	}
}

func TestRenderGraphKitLoop(t *testing.T) {
	out := graphOf(t, templateWF(t, "kit-loop"))
	lines := strings.Split(out, "\n")
	var nodes []string
	for _, l := range lines {
		if i := strings.Index(l, "●"); i >= 0 {
			f := strings.Fields(l[i:])
			nodes = append(nodes, f[1])
		}
	}
	got := strings.Join(nodes, " ")
	if !strings.Contains(got, "implementing reviewed verified pr_open ci_green ready merged") {
		t.Errorf("main path order: %s", got)
	}
	if !strings.Contains(got, "intake planned") {
		t.Errorf("intake not above planned: %s", got)
	}
	lineWith(t, out, "⇅", "owns set, spec set")
	lineWith(t, out, "stopped", "◀── any non-final state")
	lineWith(t, out, "changes → implementing", "rounds < 4")
	if strings.Count(out, "(rounds += 1)") != 1 {
		t.Errorf("count label should appear once:\n%s", out)
	}
	lineWith(t, out, "changes", "(rounds += 1)")
	if strings.Contains(out, "dropped") {
		t.Error("dropped is not in the built-in kit-loop")
	}
	if lines[len(lines)-2] != "on new commit → implementing" {
		t.Errorf("last line: %q", lines[len(lines)-2])
	}
}

func TestRenderGraphLinear(t *testing.T) {
	out := graphOf(t, chainWF(t, "a>b", "b>c"))
	if strings.Count(out, "●") != 3 || strings.Count(out, "│") != 2 {
		t.Errorf("want 3 nodes and 2 connectors:\n%s", out)
	}
	for _, s := range []string{"◀", "▶", "edges:"} {
		if strings.Contains(out, s) {
			t.Errorf("unexpected %q:\n%s", s, out)
		}
	}
}

func TestRenderGraphBackEdge(t *testing.T) {
	out := graphOf(t, chainWF(t, "a>b", "b>c", "c>a"))
	if strings.Count(out, "▶") != 1 {
		t.Fatalf("want one ▶:\n%s", out)
	}
	l := lineWith(t, out, "▶")
	if !strings.Contains(l, "a") || strings.Index(l, "▶") >= strings.Index(l, "●") {
		t.Errorf("lane should enter a's row from the left: %q", l)
	}
	if !strings.HasPrefix(l, "┌") {
		t.Errorf("lane should start with ┌: %q", l)
	}
}

func TestRenderGraphManyToOneSkip(t *testing.T) {
	out := graphOf(t, chainWF(t, "a>b", "b>c", "c>d", "d>e", "a>d", "b>d"))
	if strings.Count(out, "◀") != 1 {
		t.Errorf("want one ◀:\n%s", out)
	}
	if strings.Contains(out, "▶") {
		t.Errorf("no left lane expected:\n%s", out)
	}
	if strings.Count(out, "┐")+strings.Count(out, "┬") != 1 {
		t.Errorf("want one lane top:\n%s", out)
	}
}

func TestRenderGraphStarSource(t *testing.T) {
	out := graphOf(t, chainWF(t, "a>b", "*>s"))
	lineWith(t, out, "s", "◀── any non-final state")
	if strings.Count(out, "◀") != 1 || strings.Contains(out, "┘") {
		t.Errorf("no lane expected:\n%s", out)
	}
}

func TestRenderGraphPrevious(t *testing.T) {
	out := graphOf(t, chainWF(t, "a>b", "b>$previous"))
	l := lineWith(t, out, "↩ previous state")
	if !strings.Contains(l, "b") {
		t.Errorf("note belongs on b's row: %q", l)
	}
}

func TestRenderGraphUnreachable(t *testing.T) {
	out := graphOf(t, chainWF(t, "a>b", "z>a"))
	lines := strings.Split(out, "\n")
	if lines[len(lines)-2] != "unreachable: z" {
		t.Errorf("last line: %q", lines[len(lines)-2])
	}
	for _, l := range lines {
		if strings.Contains(l, "●") && strings.Contains(l, "z") {
			t.Errorf("z has a row: %q", l)
		}
	}
}

func TestRenderGraphMutualPair(t *testing.T) {
	out := graphOf(t, chainWF(t, "a>b", "b>a"))
	if !strings.Contains(out, "⇅") {
		t.Errorf("want ⇅:\n%s", out)
	}
	for _, s := range []string{"▶", "◀", "┌", "└"} {
		if strings.Contains(out, s) {
			t.Errorf("no lane expected, found %q:\n%s", s, out)
		}
	}
}

func TestRenderGraphUnknownGate(t *testing.T) {
	w := chainWF(t, "a>b", "b>c")
	w.AllTransitions[0].Gates = []Gate{{Kind: "futureGate"}}
	out := graphOf(t, w)
	lineWith(t, out, "│", "futureGate")
}

func TestRenderGraphJoinVsCrossing(t *testing.T) {
	// b and c both join the lane to d, and a joins the lane to e, which passes d's lane.
	out := graphOf(t, chainWF(t, "a>b", "b>c", "c>d", "d>e", "a>d", "b>d", "a>e"))
	if strings.Contains(strings.Split(out, "\n")[2], "┼") {
		t.Errorf("a joined lane must not draw as a crossing:\n%s", out)
	}
	if strings.Contains(out, "┐─") || strings.Contains(out, "┘─") {
		t.Errorf("a lane end with the line continuing must draw ┬/┴:\n%s", out)
	}
}

func TestRenderGraphWidestRowKeepsGap(t *testing.T) {
	out := graphOf(t, chainWF(t, "a>b", "b>cccccccccccc", "a>cccccccccccc"))
	if !strings.Contains(out, "cccccccccccc ◀─┘") {
		t.Errorf("want ◀─┘ after the widest row:\n%s", out)
	}
}

func TestRenderGraphLaneBottomOnJoinedRow(t *testing.T) {
	// c is a lane bottom (a>c) and the source of a farther lane (c>f).
	out := graphOf(t, chainWF(t, "a>b", "b>c", "c>d", "d>e", "e>f", "a>c", "c>f"))
	if strings.Contains(out, "┘─") || !strings.Contains(lineWith(t, out, "c"), "┴") {
		t.Errorf("lane bottom with a farther lane joining must draw ┴:\n%s", out)
	}
}

func TestRenderGraphMutualUpwardLabel(t *testing.T) {
	w := chainWF(t, "a>b", "b>a")
	w.AllTransitions[1].Gates = []Gate{{Kind: "futureGate"}}
	out := graphOf(t, w)
	if !strings.Contains(out, "⇅") {
		t.Errorf("want ⇅:\n%s", out)
	}
	for _, s := range []string{"▶", "◀", "┌", "└"} {
		if strings.Contains(out, s) {
			t.Errorf("no lane expected, found %q:\n%s", s, out)
		}
	}
	lineWith(t, out, "b → a", "futureGate")
}
