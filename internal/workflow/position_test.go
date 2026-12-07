package workflow

import (
	"strings"
	"testing"
)

func TestLineCol(t *testing.T) {
	data := []byte("ab\nécd\n\tx")
	cases := []struct{ off, line, col int }{{0, 1, 1}, {1, 1, 2}, {3, 2, 1}, {5, 2, 2}, {9, 3, 2}}
	for _, c := range cases {
		if l, col := lineCol(data, c.off); l != c.line || col != c.col {
			t.Errorf("offset %d: %d:%d, want %d:%d", c.off, l, col, c.line, c.col)
		}
	}
}

func TestParseErrorsNamePlace(t *testing.T) {
	cases := map[string][]string{
		"{\n \"name\": \"x\"\n \"version\": 1}": {"line 3, column 2"},
		"{\"name\": \"x\"":                      {"unexpected end", "line 1, column 13"},
		"{} {}":                                 {"trailing data", "line 1, column 4"},
		"{\"version\": 1.5}":                    {"version is a number; want an integer", "line 1, column 13"},
		"{\"states\": {\"a\": {\"who\": 3}}}":   {"states.a.who is a number", "column 26"},
		"{\"transitions\": [{\"from\": [1]}]}":  {"transitions[0].from[0]"},
		"{\"inital\": \"a\"}":                   {`unknown key "inital" at inital`, "line 1, column 2", `did you mean "initial"?`}, //nolint:misspell
		"{\"name\": \"é\", \"naem\": 1}":        {"column 15", `did you mean "name"?`},
		"{\"name\": \u201cw\u201d}":             {"line 1, column 10"},
		"{\"zzzzzzzz\": 1}":                     {"unknown key"},
		`{"evals": {"build": {"actors": ["ci"]}}, "transitions": [{"takes": 5}]}`: {"transitions[0].takes is a number; want a string"},
		`{"evals": {"build": {"actors": [{"name": "ci", "bogus": 1}]}}}`:          {`unknown key "bogus" at evals.build.actors[0].bogus`},
	}
	for src, want := range cases {
		_, err := Parse([]byte(src))
		if err == nil {
			t.Errorf("%q: parsed", src)
			continue
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%q: %q lacks %q", src, err, w)
			}
		}
	}
	_, err := Parse([]byte(`{"zzzzzzzz": 1}`))
	if err == nil || strings.Contains(err.Error(), "did you mean") {
		t.Errorf("far key got a suggestion: %v", err)
	}
}
