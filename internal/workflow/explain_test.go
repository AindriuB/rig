package workflow

import (
	"strings"
	"testing"
)

func TestExplainBasic(t *testing.T) {
	w, _, err := Load("basic")
	if err != nil {
		t.Fatal(err)
	}
	ex := w.Explain()
	states := map[string]ExplainState{}
	for _, s := range ex.States {
		states[s.Name] = s
	}
	if !states["open"].Initial || !states["done"].Final || !states["dropped"].Final || !states["dropped"].Drop {
		t.Errorf("states: %+v", states)
	}
	if len(ex.Moves) != len(w.AllTransitions) {
		t.Fatalf("%d moves for %d transitions", len(ex.Moves), len(w.AllTransitions))
	}
	if got := ex.Moves[0].Sentence; got != "open -> active: no conditions" {
		t.Errorf("first move: %q", got)
	}
	if got := ex.Moves[2].Sentence; !strings.Contains(got, "any state -> stopped") || !strings.Contains(got, "takes a reason") {
		t.Errorf("third move: %q", got)
	}
	if got := ex.Moves[4].Sentence; !strings.Contains(got, "the previous state") {
		t.Errorf("last move: %q", got)
	}
}

func TestExplainGates(t *testing.T) {
	w, _, err := Load("basic")
	if err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]string{
		`{"noOpenFindings":{"severity":["blocking"]}}`: "no open findings of severity blocking",
		`{"shaIsHead":true}`:                           "branch head",
		`{"counterBelow":{"counter":"n","max":3}}`:     "counter n to be below 3",
		`{"command":["true","x"]}`:                     "command true x",
	} {
		var g Gate
		if err := g.UnmarshalJSON([]byte(kind)); err != nil {
			t.Fatal(err)
		}
		if got := gateSentence(g); !strings.Contains(got, want) {
			t.Errorf("%s: %q lacks %q", kind, got, want)
		}
	}
	_ = w
}
