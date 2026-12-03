package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/forge/forgetest"
)

func TestTaskLandedProofs(t *testing.T) {
	merged := func(e *cleanEnv) *forgetest.Forge {
		return &forgetest.Forge{PRs: []forge.PullRequest{{Number: 5, State: forge.StateMerged, Base: "main", Head: "task/x", HeadSHA: e.tip}}}
	}

	// On origin/main: ancestor, offline, and the JSON shape.
	e := newCleanEnv(t, cleanFlow(t, ""), true, false)
	r := rig(t, e.repo, nil, e.env, "task", "landed", "x", "--json")
	doc := oneDoc(t, r.out)
	if r.code != 0 || doc["slug"] != "x" || doc["sha"] != e.tip || doc["landed"] != true || doc["proof"] != "ancestor" {
		t.Fatalf("ancestor: %+v", r)
	}

	// Not on main: exit 1 offline, exit 0 with the forge proof under --online,
	// and exit 1 when the PR was merged at another head.
	e = newCleanEnv(t, cleanFlow(t, ""), false, false)
	if r := rig(t, e.repo, nil, e.env, "task", "landed", "x"); r.code != 1 || !strings.Contains(r.out, "not landed") {
		t.Fatalf("not landed: %+v", r)
	}
	r = rig(t, e.repo, merged(e), e.env, "task", "landed", "x", "--online", "--json")
	if doc := oneDoc(t, r.out); r.code != 0 || doc["proof"] != "forge" {
		t.Fatalf("forge: %+v", r)
	}
	other := strings.Repeat("b", 40)
	if r := rig(t, e.repo, merged(e), e.env, "task", "landed", "x", "--online", "--sha", other); r.code != 1 {
		t.Fatalf("other sha: %+v", r)
	}
	// An explicit --sha is checked instead of the branch tip.
	if r := rig(t, e.repo, nil, e.env, "task", "landed", "x", "--sha", e.tip); r.code != 1 {
		t.Fatalf("--sha: %+v", r)
	}
	if r := rig(t, e.repo, nil, e.env, "task", "landed", "x", "--sha", "abc"); r.code != 2 {
		t.Fatalf("short --sha: %+v", r)
	}
	// A forge that fails is an error, never "not landed".
	if r := rig(t, e.repo, &forgetest.Forge{Err: errors.New("boom")}, e.env, "task", "landed", "x", "--online"); r.code != 2 {
		t.Fatalf("forge down: %+v", r)
	}
}

func TestTaskLandedUnknownDefaultBranchExits2(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	gitc(t, e.repo, "remote", "remove", "origin")
	gitc(t, e.repo, "branch", "-m", "main", "feature")
	r := rig(t, e.repo, nil, e.env, "task", "landed", "x", "--json")
	if doc := oneDoc(t, r.out); r.code != 2 || doc["error"] == nil {
		t.Fatalf("%+v", r)
	}
}

// The merged transition's command gate refuses a sha that has not landed and
// allows one that has. The test binary stands in for rig.
func TestTaskLandedAsMergedGate(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv, err := json.Marshal([]string{exe, "task", "landed", "{slug}", "--sha", "{sha}"})
	if err != nil {
		t.Fatal(err)
	}
	flow := cleanFlow(t, string(argv))
	// The gate child inherits this process's env: keep it off the real home.
	t.Setenv("RIG_HOOK_REENTER", "1")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("RIG_WORKFLOW", flow)

	e := newCleanEnv(t, flow, false, false)
	r := e.move(t, "merged", "--sha", e.tip)
	if r.code != 1 || !strings.Contains(r.errOut, "command") || !strings.Contains(r.errOut, "exited 1") {
		t.Fatalf("unlanded sha: %+v", r)
	}
	gitc(t, e.repo, "push", "-q", "origin", "task/x:main")
	if r := e.move(t, "merged", "--sha", e.tip); r.code != 0 {
		t.Fatalf("landed sha: %+v", r)
	}
}

// A bad flag before --json still yields one JSON document, and one stderr line.
func TestTaskLandedBadFlagBeforeJSON(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), true, false)
	r := rig(t, e.repo, nil, e.env, "task", "landed", "x", "--bogus", "--json")
	doc := oneDoc(t, r.out)
	if r.code != 2 || doc["error"] == nil || strings.Count(strings.TrimSpace(r.errOut), "\n") != 0 {
		t.Fatalf("bad flag: %+v", r)
	}
}
