package workflow

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

// wideLines reports the lines of s wider than 100 runes.
func wideLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if utf8.RuneCountInString(l) > 100 {
			out = append(out, l)
		}
	}
	return out
}

// checkGolden compares got with testdata/render/<name>.golden, or rewrites it
// with -update, and fails on a line wider than 100 runes.
func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	for _, l := range wideLines(got) {
		t.Errorf("%s: line wider than 100 runes: %q", name, l)
	}
	path := filepath.Join("testdata", "render", name+".golden")
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s:\n got: %q\nwant: %q", name, got, want)
	}
}

// templateWF parses a built-in template.
func templateWF(t *testing.T, name string) *Workflow {
	t.Helper()
	data, ok := Template(name)
	if !ok {
		t.Fatalf("no template %q", name)
	}
	w, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func findTr(t *testing.T, w *Workflow, from, to string) Transition {
	t.Helper()
	for _, tr := range w.AllTransitions {
		for _, f := range tr.From {
			if f == from && tr.To == to {
				return tr
			}
		}
	}
	t.Fatalf("no transition %s -> %s", from, to)
	return Transition{}
}

func TestGateLabel(t *testing.T) {
	w := templateWF(t, "kit-loop")
	cases := map[string]Gate{
		"owns set":            findTr(t, w, "intake", "planned").Gates[0],
		"deps merged":         {Kind: GateDependsIn, States: []string{"merged"}},
		"deps merged|dropped": {Kind: GateDependsIn, States: []string{"merged", "dropped"}},
		"rounds < 4":          findTr(t, w, "changes", "implementing").Gates[0],
		"no open findings":    {Kind: GateNoOpenFindings},
		"sha is head":         {Kind: GateShaIsHead},
		"sha = verified":      {Kind: GateShaIs, State: "verified"},
		"command":             {Kind: GateCommand, Argv: []string{"a", "b"}},
		"gate":                {},
	}
	for want, g := range cases {
		if got := gateLabel(g); got != want {
			t.Errorf("gateLabel = %q, want %q", got, want)
		}
	}
	w2, err := Parse([]byte(`{"name":"x","version":1,"initial":"a","states":{"a":{}},"transitions":[{"from":"a","to":"a","gates":[{"futureGate":1}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := gateLabel(w2.AllTransitions[0].Gates[0]); got != "futureGate" {
		t.Errorf("unknown gate label = %q", got)
	}
}

func TestEdgeAndCountLabel(t *testing.T) {
	w := templateWF(t, "kit-loop")
	if got := edgeLabel(findTr(t, w, "intake", "planned")); got != "owns set, spec set" {
		t.Errorf("intake->planned = %q", got)
	}
	if got := edgeLabel(findTr(t, w, "verified", "pr_open")); got != "takes pr" {
		t.Errorf("verified->pr_open = %q", got)
	}
	if got := edgeLabel(Transition{}); got != "" {
		t.Errorf("empty = %q", got)
	}
	if got := countLabel(findTr(t, w, "implementing", "changes")); got != "(rounds += 1)" {
		t.Errorf("count = %q", got)
	}
	if got := countLabel(findTr(t, w, "changes", "implementing")); got != "" {
		t.Errorf("empty count = %q", got)
	}
}

func TestStateOrder(t *testing.T) {
	w := templateWF(t, "kit-loop")
	reached, unreachable := stateOrder(w)
	if len(reached) == 0 || reached[0] != "planned" {
		t.Fatalf("reached = %v", reached)
	}
	for _, s := range []string{"stopped", "resumed"} {
		found := false
		for _, r := range reached {
			found = found || r == s
		}
		if !found {
			t.Errorf("%s not reached: %v", s, reached)
		}
	}
	if len(unreachable) != 0 {
		t.Errorf("unreachable = %v", unreachable)
	}
	r2, u2 := stateOrder(w)
	if !reflect.DeepEqual(reached, r2) || !reflect.DeepEqual(unreachable, u2) {
		t.Error("stateOrder not deterministic")
	}

	h := &Workflow{Initial: "a",
		States: map[string]State{"a": {}, "b": {Final: true}, "z": {}},
		AllTransitions: []Transition{
			{From: StateList{"a"}, To: Previous},
			{From: StateList{"a"}, To: "b"},
		}}
	reached, unreachable = stateOrder(h)
	if !reflect.DeepEqual(reached, []string{"a", "b"}) || !reflect.DeepEqual(unreachable, []string{"z"}) {
		t.Errorf("hand-built: %v %v", reached, unreachable)
	}
}

func TestStateMarkers(t *testing.T) {
	w := templateWF(t, "kit-loop")
	if got := stateMarkers(w.States["ready"]); !reflect.DeepEqual(got, []string{"(human)"}) {
		t.Errorf("ready = %v", got)
	}
	if got := stateMarkers(State{Final: true, Drop: true}); !reflect.DeepEqual(got, []string{"(final)", "(drop)"}) {
		t.Errorf("final drop = %v", got)
	}
	if got := stateMarkers(w.States["implementing"]); got != nil {
		t.Errorf("implementing = %v", got)
	}
}

func TestPadAndNewCommit(t *testing.T) {
	if got := padRight("ab", 4); got != "ab  " {
		t.Errorf("pad = %q", got)
	}
	if got := padRight("abcd", 4); got != "abcd  " {
		t.Errorf("pad wide = %q", got)
	}
	if got := padRight("──", 3); got != "── " {
		t.Errorf("pad runes = %q", got)
	}
	if got := onNewCommitLine(&Workflow{}); got != "" {
		t.Errorf("unset = %q", got)
	}
	if got := onNewCommitLine(&Workflow{OnNewCommit: "changes"}); got != "on new commit → changes" {
		t.Errorf("set = %q", got)
	}
}

// The golden helper and shared notes are used by the view tasks; keep them
// referenced until those land.
var _ = checkGolden

func TestSharedNotes(t *testing.T) {
	if *updateGolden {
		t.Skip("updating goldens")
	}
	if anyNote == "" || previousNote == "" {
		t.Error("shared note is empty")
	}
}

func TestGoldenWidthCheck(t *testing.T) {
	if got := wideLines(strings.Repeat("─", 101)); len(got) != 1 {
		t.Errorf("101 runes not flagged: %v", got)
	}
	if got := wideLines("x\n" + strings.Repeat("─", 100)); len(got) != 0 {
		t.Errorf("100 runes flagged: %v", got)
	}
}

func TestAuditA5TreeAndGraphReachOnNewCommitState(t *testing.T) {
	w, err := Parse([]byte(onNewCommitOnly))
	if err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"tree": RenderTree(w), "graph": RenderGraph(w)} {
		if strings.Contains(out, "unreachable") {
			t.Errorf("%s:\n%s", name, out)
		}
	}
	if out := RenderGraph(w); !strings.Contains(out, "● r") || !strings.Contains(out, "● s") {
		t.Errorf("graph lacks r or s:\n%s", out)
	}
}
