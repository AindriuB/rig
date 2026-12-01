package workflow

import "testing"

func TestClosest(t *testing.T) {
	cases := []struct {
		in    string
		cands []string
		want  string
	}{
		{"intial", []string{"initial", "name"}, "initial"}, //nolint:misspell
		{"reveiw", []string{"review", "done"}, "review"},   //nolint:misspell
		{"zzzzzz", []string{"review", "done"}, ""},
		{"ab", []string{"cd", "ef"}, ""},       // distance 2 is not smaller than the length
		{"abc", []string{"bbb", "abd"}, "abd"}, // tie goes to the alphabetically first
		{"é", []string{"e"}, ""},
		{"stirng", []string{"string", "text", "int"}, "string"},
	}
	for _, c := range cases {
		if got := closest(c.in, c.cands); got != c.want {
			t.Errorf("closest(%q, %v) = %q, want %q", c.in, c.cands, got, c.want)
		}
	}
}

func TestEditDistanceCountsCharacters(t *testing.T) {
	if d := editDistance("café", "cafe"); d != 1 {
		t.Errorf("distance %d, want 1", d)
	}
}
