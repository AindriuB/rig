package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/forge/forgetest"
)

// cleanFlow is a workflow with a merged state, a drop state and, when gate
// is set, rig task landed as the merged transition's command gate.
func cleanFlow(t *testing.T, gate string) string {
	t.Helper()
	g := ""
	if gate != "" {
		g = `, "gates": [{ "command": ` + gate + ` }]`
	}
	wf := `{
  "name": "c", "version": 1, "initial": "open", "branch": "task/{slug}",
  "states": { "open": { "action": "start" }, "merged": { "final": true }, "dropped": { "final": true, "drop": true } },
  "transitions": [
    { "from": "open", "to": "merged", "takes": "sha"` + g + ` },
    { "from": "*", "to": "dropped", "takes": "reason" }
  ]
}`
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// cleanEnv is a repository with origin, a task `x` whose worktree holds one
// commit, and the env that makes rig read the test workflow.
type cleanEnv struct {
	repo, wt, tip string
	env           map[string]string
}

// newCleanEnv makes task x with a worktree and one commit. When merge is set,
// the commit is on origin's main and local origin/main is left stale if stale.
func newCleanEnv(t *testing.T, flow string, onMain, stale bool) *cleanEnv {
	t.Helper()
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@example.com")
	}
	repo, _ := newRepo(t)
	home := t.TempDir()
	e := &cleanEnv{repo: repo, env: map[string]string{"RIG_WORKFLOW": flow, "HOME": home, "USERPROFILE": home}}
	e.wt = filepath.Join(filepath.Dir(repo), "wt-x")
	gitc(t, repo, "worktree", "add", "-q", "-b", "task/x", e.wt)
	if err := os.WriteFile(filepath.Join(e.wt, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, e.wt, "add", ".")
	gitc(t, e.wt, "commit", "-q", "-m", "work")
	e.tip = gitc(t, e.wt, "rev-parse", "HEAD")
	if r := rig(t, repo, nil, e.env, "task", "new", "--slug", "x", "--title", "X"); r.code != 0 {
		t.Fatalf("task new: %+v", r)
	}
	if onMain {
		old := gitc(t, repo, "rev-parse", "refs/remotes/origin/main")
		gitc(t, repo, "push", "-q", "origin", "task/x:main")
		if stale {
			gitc(t, repo, "update-ref", "refs/remotes/origin/main", old)
		}
	}
	return e
}

// base is the commit the task branched from; recording it as the merged sha
// leaves ancestry and the forge as the only proofs.
func (e *cleanEnv) base(t *testing.T) string {
	t.Helper()
	return gitc(t, e.repo, "rev-parse", "main")
}

func (e *cleanEnv) move(t *testing.T, state string, extra ...string) result {
	t.Helper()
	return rig(t, e.repo, nil, e.env, append([]string{"task", "move", "x", state}, extra...)...)
}

// oneDoc decodes stdout as exactly one JSON document.
func oneDoc(t *testing.T, out string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("stdout is not a JSON document: %v\n%s", err, out)
	}
	if dec.More() {
		t.Fatalf("stdout holds more than one document:\n%s", out)
	}
	return doc
}

var cleanQuiet = []string{"--no-open-files-check", "--min-age", "0", "--no-sizes"}

func TestCleanPreviewThenApply(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), true, false)
	if r := e.move(t, "merged", "--sha", e.tip); r.code != 0 {
		t.Fatalf("move: %+v", r)
	}
	r := rig(t, e.repo, nil, e.env, append([]string{"clean"}, cleanQuiet...)...)
	if r.code != 0 || !strings.Contains(r.out, "remove  worktree  "+e.wt+"  proof=ancestor") ||
		!strings.Contains(r.out, "remove  branch  task/x  proof=ancestor") || !strings.Contains(r.out, "would free 0 bytes") {
		t.Fatalf("preview: %+v", r)
	}
	if _, err := os.Stat(e.wt); err != nil {
		t.Fatalf("preview removed the worktree: %v", err)
	}

	r = rig(t, e.repo, nil, e.env, append([]string{"clean", "--apply", "--json"}, cleanQuiet...)...)
	doc := oneDoc(t, r.out)
	if r.code != 0 || doc["applied"] != true || doc["default"] != "main" {
		t.Fatalf("apply: %+v", r)
	}
	if _, err := os.Stat(e.wt); !os.IsNotExist(err) {
		t.Fatalf("worktree still there: %v", err)
	}
	if gitc(t, e.repo, "branch", "--list", "task/x") != "" {
		t.Fatal("branch not deleted")
	}
}

func TestCleanFetchRefreshesTheDefaultBranch(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), true, true)
	if r := e.move(t, "merged", "--sha", e.base(t)); r.code != 0 {
		t.Fatalf("move: %+v", r)
	}
	r := rig(t, e.repo, nil, e.env, append([]string{"clean", "--apply"}, cleanQuiet...)...)
	if r.code != 0 || !strings.Contains(r.out, "reason=unproven") {
		t.Fatalf("without --fetch the stale origin/main proves nothing: %+v", r)
	}
	r = rig(t, e.repo, nil, e.env, append([]string{"clean", "--apply", "--fetch"}, cleanQuiet...)...)
	if r.code != 0 || !strings.Contains(r.out, "removed  worktree") {
		t.Fatalf("--fetch: %+v", r)
	}
}

func TestCleanExitCodes(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	if r := e.move(t, "merged", "--sha", e.base(t)); r.code != 0 {
		t.Fatalf("move: %+v", r)
	}
	// Exit 1: the single target is kept (its commit never landed), and a
	// --sha that does not match is also a keep.
	for _, sha := range []string{e.tip, strings.Repeat("a", 40)} {
		r := rig(t, e.repo, nil, e.env, append([]string{"clean", "--apply", "--json", "--branch", "task/x", "--sha", sha}, cleanQuiet...)...)
		doc := oneDoc(t, r.out)
		if r.code != 1 || doc["error"] != nil {
			t.Fatalf("--sha %s: %+v", sha, r)
		}
	}
	if _, err := os.Stat(e.wt); err != nil {
		t.Fatalf("a kept target was removed: %v", err)
	}
}

// An item that fails under --apply exits 1, with one JSON document.
func TestCleanFailedItemExits1(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions not enforced")
	}
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	cfg := filepath.Join(e.env["HOME"], ".rig")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"clean":{"buildDirs":["target/wt-{n}"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.repo, ".gitignore"), []byte("target/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A folder whose contents cannot be unlinked makes the removal fail.
	locked := filepath.Join(e.repo, "target", "wt-7", "sub")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "out.o"), []byte("o"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	r := rig(t, e.repo, nil, e.env, append([]string{"clean", "--apply", "--json"}, cleanQuiet...)...)
	doc := oneDoc(t, r.out)
	failed := false
	for _, it := range doc["items"].([]any) {
		if m := it.(map[string]any); m["kind"] == "buildDir" && m["action"] == "failed" {
			failed = true
		}
	}
	if r.code != 1 || doc["error"] != nil || !failed {
		t.Fatalf("failed removal: %+v", r)
	}
}

func TestCleanUsageAndEnvironmentErrors(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	notRepo := t.TempDir()
	for name, c := range map[string]struct {
		dir  string
		args []string
	}{
		"unknown flag":  {e.repo, []string{"clean", "--frobnicate", "--json"}},
		"sha alone":     {e.repo, []string{"clean", "--sha", strings.Repeat("a", 40), "--json"}},
		"bad min-age":   {e.repo, []string{"clean", "--min-age", "soon", "--json"}},
		"not a repo":    {notRepo, []string{"clean", "--json"}},
		"offline extra": {e.repo, []string{"clean", "stray", "--json"}},
	} {
		r := rig(t, c.dir, nil, e.env, c.args...)
		doc := oneDoc(t, r.out)
		if r.code != 2 || doc["error"] == nil {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// A malformed user config exits 2 with one JSON document.
func TestCleanMalformedConfigExits2(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	cfg := filepath.Join(e.env["HOME"], ".rig")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	r := rig(t, e.repo, nil, e.env, append([]string{"clean", "--json"}, cleanQuiet...)...)
	doc := oneDoc(t, r.out)
	if r.code != 2 || doc["error"] == nil {
		t.Fatalf("%+v", r)
	}
}

func TestCleanUnknownDefaultBranchChangesNothing(t *testing.T) {
	root := t.TempDir()
	gitc(t, root, "init", "-q", "-b", "feature")
	gitc(t, root, "commit", "-q", "--allow-empty", "-m", "first")
	wt := filepath.Join(t.TempDir(), "wt")
	gitc(t, root, "worktree", "add", "-q", "-b", "task/y", wt)
	r := rig(t, root, nil, map[string]string{"RIG_WORKFLOW": cleanFlow(t, "")}, "clean", "--apply", "--json")
	doc := oneDoc(t, r.out)
	if r.code != 2 || doc["error"] == nil || !strings.Contains(r.errOut, "default branch") {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree changed: %v", err)
	}
}

func TestCleanOnlineUnreachableForgeExits2(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	if r := e.move(t, "merged", "--sha", e.tip); r.code != 0 {
		t.Fatalf("move: %+v", r)
	}
	f := &forgetest.Forge{Err: errors.New("forge down")}
	r := rig(t, e.repo, f, e.env, append([]string{"clean", "--online", "--json"}, cleanQuiet...)...)
	doc := oneDoc(t, r.out)
	if r.code != 2 || doc["error"] == nil {
		t.Fatalf("%+v", r)
	}
}
