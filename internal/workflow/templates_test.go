package workflow

import (
	"reflect"
	"strings"
	"testing"
)

func TestTemplates(t *testing.T) {
	want := []string{"kit-loop", "minimal", "pr-gated"}
	if got := Templates(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Templates() = %v, want %v", got, want)
	}
	for _, n := range want {
		data, ok := Template(n)
		if !ok {
			t.Fatalf("Template(%q) missing", n)
		}
		w, err := Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		if ps := w.Validate(); len(ps) > 0 {
			t.Errorf("%s: %v", n, ps)
		}
	}
	if _, ok := Template("nope"); ok {
		t.Error("Template(nope) found")
	}
}

func TestLoadRefusesTemplateName(t *testing.T) {
	_, _, err := Load("pr-gated")
	if err == nil || !strings.Contains(err.Error(), "no preset") {
		t.Fatalf("Load(pr-gated) err = %v, want unknown preset", err)
	}
}
