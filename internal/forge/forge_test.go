package forge

import "testing"

func TestRollup(t *testing.T) {
	c := func(states ...CheckState) []Check {
		var out []Check
		for _, s := range states {
			out = append(out, Check{State: s})
		}
		return out
	}
	cases := []struct {
		checks []Check
		want   CI
	}{
		{nil, CINone},
		{c(CheckPass, CheckSkipped), CIGreen},
		{c(CheckSkipped), CIGreen},
		{c(CheckPass, CheckPending), CIRunning},
		{c(CheckPending, CheckFail), CIRed},
		{c(CheckPass, CheckCancel), CIRed},
	}
	for _, tc := range cases {
		if got := Rollup(tc.checks); got != tc.want {
			t.Errorf("Rollup(%v) = %s, want %s", tc.checks, got, tc.want)
		}
	}
}

func TestKindForHost(t *testing.T) {
	cases := map[string]Kind{
		"github.com":         GitHub,
		"GitHub.com":         GitHub,
		"github.example.com": GitHub,
		"ghe.corp.net":       GitHub,
		"gitlab.com":         GitLab,
		"gitlab.example.com": GitLab,
		"git.example.com":    "",
		"notgithub.com":      "",
		"":                   "",
	}
	for host, want := range cases {
		got, ok := KindForHost(host)
		if got != want || ok != (want != "") {
			t.Errorf("KindForHost(%q) = %q, %v; want %q", host, got, ok, want)
		}
	}
}

func TestMatchRun(t *testing.T) {
	runs := []Run{
		{ID: 5, File: "ci.yml", Workflow: "CI", Event: "push", Branch: "v1"},
		{ID: 4, File: "release.yaml", Workflow: "Release", Event: "release", Branch: "v1"},
		{ID: 3, File: "release.yaml", Workflow: "Release", Event: "push", Branch: "main"},
		{ID: 2, File: "release.yaml", Workflow: "Release", Event: "push", Branch: "v1"},
		{ID: 1, File: "release.yaml", Workflow: "Release", Event: "push", Branch: "v1"},
	}
	for _, tc := range []struct {
		filter RunFilter
		want   int64 // 0 means no match
	}{
		{RunFilter{}, 5},
		{RunFilter{Workflow: "release.yaml"}, 4},
		{RunFilter{Workflow: "Release", Event: "push"}, 3},
		{RunFilter{Workflow: "release.yaml", Event: "push", Branch: "v1"}, 2},
		{RunFilter{Branch: "v2"}, 0},
		{RunFilter{Workflow: "release"}, 0},
		{RunFilter{Workflow: "release.yml"}, 0},
	} {
		got, ok := MatchRun(runs, tc.filter)
		if got.ID != tc.want || ok != (tc.want != 0) {
			t.Errorf("MatchRun(%+v) = %d, %v; want %d", tc.filter, got.ID, ok, tc.want)
		}
	}
}
