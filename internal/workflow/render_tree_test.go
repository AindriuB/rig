package workflow

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func treeWF(t *testing.T, states, transitions string) *Workflow {
	t.Helper()
	w, err := Parse([]byte(`{"name":"x","version":1,"initial":"a","states":{` + states +
		`},"transitions":[` + transitions + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func lineWith(t *testing.T, out string, subs ...string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		ok := true
		for _, s := range subs {
			ok = ok && strings.Contains(l, s)
		}
		if ok {
			return l
		}
	}
	t.Fatalf("no line with %q in:\n%s", subs, out)
	return ""
}

func TestRenderTreeGoldens(t *testing.T) {
	for _, name := range []string{"kit-loop", "minimal", "pr-gated"} {
		w := templateWF(t, name)
		got := RenderTree(w)
		checkGolden(t, "tree-"+name, got)
		if RenderTree(w) != got {
			t.Errorf("%s: not deterministic", name)
		}
		if !strings.HasSuffix(got, "\n") || strings.HasSuffix(got, "\n\n") {
			t.Errorf("%s: want exactly one trailing newline", name)
		}
		for s := range w.States {
			if !strings.Contains(got, s) {
				t.Errorf("%s: state %s missing", name, s)
			}
		}
		checkActionColumn(t, name, got)
	}
}

// checkActionColumn fails unless every expanded-state line puts its action at
// one rune column.
func checkActionColumn(t *testing.T, name, out string) {
	t.Helper()
	col, n := -1, 0
	for _, l := range strings.Split(out, "\n") {
		if l == "" || strings.HasPrefix(l, "*") || strings.HasPrefix(l, "on new") ||
			strings.HasPrefix(l, "unreachable") || strings.Contains(l, "↩") {
			continue
		}
		body := strings.TrimLeft(l, " │├└─")
		i := strings.Index(body, "  ")
		if i < 0 {
			t.Errorf("%s: no action column in %q", name, l)
			continue
		}
		n++
		for body[i] == ' ' {
			i++
		}
		c := utf8.RuneCountInString(l) - utf8.RuneCountInString(body[i:])
		if col >= 0 && c != col {
			t.Errorf("%s: action at column %d, want %d: %q", name, c, col, l)
		}
		col = c
	}
	if n == 0 {
		t.Errorf("%s: no expanded lines", name)
	}
}

func TestRenderTreeKitLoop(t *testing.T) {
	out := RenderTree(templateWF(t, "kit-loop"))
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "planned (start)") {
		t.Errorf("line 1 = %q", lines[0])
	}
	lineWith(t, out, "[owns set, spec set]", "↩")
	lineWith(t, out, "changes", "(rounds += 1)")
	l := lineWith(t, out, "implementing", "[rounds < 4]")
	if strings.Contains(l, "+=") {
		t.Errorf("count on %q", l)
	}
	lineWith(t, out, "* → stopped")
	if strings.Contains(out, "dropped") {
		t.Error("dropped drawn")
	}
	if lines[len(lines)-2] != "on new commit → implementing" {
		t.Errorf("last line = %q", lines[len(lines)-2])
	}
}

func TestRenderTreeChain(t *testing.T) {
	w := treeWF(t, `"a":{},"b":{},"c":{"final":true}`,
		`{"from":"a","to":"b"},{"from":"b","to":"c"}`)
	out := RenderTree(w)
	for _, s := range []string{"a", "b", "c"} {
		n := 0
		for _, l := range strings.Split(out, "\n") {
			f := strings.Fields(strings.TrimLeft(l, "│├└─ "))
			if len(f) > 0 && f[0] == s {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s appears %d times:\n%s", s, n, out)
		}
	}
	if strings.Contains(out, "↩") {
		t.Errorf("revisit mark:\n%s", out)
	}
}

func TestRenderTreeBackEdge(t *testing.T) {
	w := treeWF(t, `"a":{},"b":{}`, `{"from":"a","to":"b"},{"from":"b","to":"a"}`)
	out := RenderTree(w)
	if strings.Count(out, "(start)") != 1 {
		t.Errorf("a expanded twice:\n%s", out)
	}
	lineWith(t, out, "└─ a ↩")
}

func TestRenderTreeStarSource(t *testing.T) {
	w := treeWF(t, `"a":{},"s":{"action":"decide"}`, `{"from":"*","to":"s"}`)
	out := RenderTree(w)
	lineWith(t, out, "* → s")
	if strings.Contains(out, "├─ s") || strings.Contains(out, "└─ s") {
		t.Errorf("star edge drawn as child:\n%s", out)
	}
	if strings.Contains(out, "unreachable") {
		t.Errorf("star target unreachable:\n%s", out)
	}
}

func TestRenderTreePrevious(t *testing.T) {
	w := treeWF(t, `"a":{},"b":{}`, `{"from":"a","to":"b"},{"from":"b","to":"$previous"}`)
	lineWith(t, RenderTree(w), "↩ previous state")
}

func TestRenderTreeUnreachable(t *testing.T) {
	w := treeWF(t, `"a":{},"b":{},"z":{}`, `{"from":"a","to":"b"}`)
	out := RenderTree(w)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if lines[len(lines)-1] != "unreachable: z" {
		t.Errorf("last = %q", lines[len(lines)-1])
	}
	if strings.Count(out, "z") != 1 {
		t.Errorf("z elsewhere:\n%s", out)
	}
}

func TestRenderTreeUnknownGate(t *testing.T) {
	w := treeWF(t, `"a":{},"b":{}`, `{"from":"a","to":"b","gates":[{"futureGate":1}]}`)
	lineWith(t, RenderTree(w), "[futureGate]")
}

func TestRenderTreeStarSubtree(t *testing.T) {
	w := treeWF(t, `"a":{},"s":{},"x":{"action":"ax"},"y":{},"g":{"action":"ag"}`,
		`{"from":"*","to":"s"},{"from":"s","to":"x"},{"from":"s","to":"y"},{"from":"x","to":"g"}`)
	out := RenderTree(w)
	lineWith(t, out, "g", "ag")
	if strings.Contains(out, "unreachable") {
		t.Errorf("unexpected unreachable:\n%s", out)
	}
}

func TestAuditA5TreeDrawsOnNewCommitStates(t *testing.T) {
	w, err := Parse([]byte(onNewCommitOnly))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range strings.Split(RenderTree(w), "\n") {
		got = append(got, strings.Join(strings.Fields(l), " "))
	}
	want := "on new commit → r -\n├─ b [takes sha] ↩\n└─ s -\n└─ z ↩\n"
	if out := strings.Join(got, "\n"); !strings.HasSuffix(out, want) {
		t.Errorf("want suffix:\n%s\ngot:\n%s", want, out)
	}
}
