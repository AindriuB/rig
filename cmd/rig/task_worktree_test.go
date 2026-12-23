package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/git"
)

// isolate gives the process a git identity, no user git config and an empty
// home directory, so config and merges behave the same everywhere.
func isolate(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	for k, v := range map[string]string{
		"HOME": home, "USERPROFILE": home,
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_SYSTEM": os.DevNull,
	} {
		t.Setenv(k, v)
	}
	return home
}

func writeGlobalConfig(t *testing.T, home, body string) {
	t.Helper()
	dir := filepath.Join(home, ".rig")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func taskPath(repo, slug string) string {
	return filepath.Join(repo, "docs", "plan", "tasks", slug+".md")
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// AC1: worktree, branch, base and marker, and the four output lines.
func TestTaskStart(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	main := gitc(t, repo, "rev-parse", "main")

	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	wt := filepath.Join(repo, ".worktrees", "repo", "08-bar")
	tf := filepath.ToSlash(taskPath(repo, "08-bar"))
	want := "WORKTREE: " + wt + "\nBRANCH:   task/08-bar\nBASE:     main @ " + main[:7] + " (local)\nOWNS:     enforced from " + tf + "\n"
	if r.code != 0 || r.out != want || r.errOut != "" {
		t.Fatalf("start: %+v\nwant out %q", r, want)
	}
	if got := gitc(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); got != "task/08-bar" {
		t.Fatalf("worktree branch = %q", got)
	}
	if got := gitc(t, wt, "rev-parse", "HEAD"); got != main {
		t.Fatalf("worktree starts at %s, want main %s", got, main)
	}
	gitDir := gitc(t, wt, "rev-parse", "--absolute-git-dir")
	got, err := os.ReadFile(filepath.Join(gitDir, "kit-task"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != tf+"\n" {
		t.Fatalf("marker = %q, want %q", got, tf+"\n")
	}
	if strings.Contains(string(got), `\`) {
		t.Fatalf("marker has a backslash: %q", got)
	}
	if out := gitc(t, wt, "status", "--porcelain"); out != "" {
		t.Fatalf("the marker shows in status: %q", out)
	}
}

func TestTaskStartJSONAndRepoFlag(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	r := rig(t, t.TempDir(), nil, nil, "task", "start", "08-bar", "--json", "--repo", repo)
	if r.code != 0 {
		t.Fatalf("start: %+v", r)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(r.out), &got); err != nil {
		t.Fatalf("%v: %q", err, r.out)
	}
	want := map[string]string{
		"worktree": filepath.Join(repo, ".worktrees", "repo", "08-bar"),
		"branch":   "task/08-bar", "base": "main", "baseSha": gitc(t, repo, "rev-parse", "main"),
		"taskFile": filepath.ToSlash(taskPath(repo, "08-bar")),
	}
	if len(got) != len(want) {
		t.Fatalf("json = %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("json[%s] = %q, want %q", k, got[k], v)
		}
	}
}

// AC2: the task file lookup and the refusals.
func TestTaskStartFindsTheWorkspaceTaskFile(t *testing.T) {
	isolate(t)
	ws, child, _ := newWorkspace(t)
	writeTask(t, ws, "09-ws.md")
	r := rig(t, child, nil, nil, "task", "start", "09-ws")
	wt := filepath.Join(child, ".worktrees", "code", "09-ws")
	tf := filepath.ToSlash(taskPath(ws, "09-ws"))
	if r.code != 0 || !strings.Contains(r.out, "WORKTREE: "+wt+"\n") || !strings.Contains(r.out, "OWNS:     enforced from "+tf+"\n") {
		t.Fatalf("start: %+v", r)
	}
	gitDir := gitc(t, wt, "rev-parse", "--absolute-git-dir")
	if b, _ := os.ReadFile(filepath.Join(gitDir, "kit-task")); string(b) != tf+"\n" {
		t.Fatalf("marker = %q", b)
	}
}

func TestTaskStartPrefersTheRepoTaskFile(t *testing.T) {
	isolate(t)
	ws, child, _ := newWorkspace(t)
	writeTask(t, ws, "09-ws.md")
	writeTask(t, child, "09-ws.md")
	r := rig(t, child, nil, nil, "task", "start", "09-ws")
	if tf := filepath.ToSlash(taskPath(child, "09-ws")); r.code != 0 || !strings.Contains(r.out, "enforced from "+tf+"\n") {
		t.Fatalf("start: %+v", r)
	}
}

func TestTaskStartTaskFileOverride(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	other := filepath.Join(t.TempDir(), "x.md")
	if err := os.WriteFile(other, []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := rig(t, repo, nil, nil, "task", "start", "zz-1", "--task-file", other)
	if r.code != 0 || !strings.Contains(r.out, "enforced from "+filepath.ToSlash(other)+"\n") {
		t.Fatalf("start: %+v", r)
	}
	wt := filepath.Join(repo, ".worktrees", "repo", "zz-1")
	gitDir := gitc(t, wt, "rev-parse", "--absolute-git-dir")
	if b, _ := os.ReadFile(filepath.Join(gitDir, "kit-task")); string(b) != filepath.ToSlash(other)+"\n" {
		t.Fatalf("marker = %q", b)
	}
	// An override that is not a file is refused, and nothing is made.
	r = rig(t, repo, nil, nil, "task", "start", "zz-2", "--task-file", filepath.Join(t.TempDir(), "missing.md"))
	if r.code != 1 || exists(filepath.Join(repo, ".worktrees", "repo", "zz-2")) {
		t.Fatalf("missing override: %+v", r)
	}
	if ok := gitc(t, repo, "branch", "--list", "task/zz-2"); ok != "" {
		t.Fatalf("branch made: %q", ok)
	}
}

func TestTaskStartRefusals(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	writeTask(t, repo, "08-baz.md")

	// No task file: exit 1, nothing created.
	r := rig(t, repo, nil, nil, "task", "start", "nope-1")
	if r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "nope-1.md") {
		t.Fatalf("no task file: %+v", r)
	}
	if exists(filepath.Join(repo, ".worktrees")) || gitc(t, repo, "branch", "--list", "task/nope-1") != "" {
		t.Fatal("no task file: something was created")
	}
	// An exact name is needed: 08 is not 08-bar.
	if r := rig(t, repo, nil, nil, "task", "start", "08"); r.code != 1 {
		t.Fatalf("id only: %+v", r)
	}

	// The path exists.
	wt := filepath.Join(repo, ".worktrees", "repo", "08-bar")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	r = rig(t, repo, nil, nil, "task", "start", "08-bar")
	if r.code != 1 || !strings.Contains(r.errOut, "already exists") {
		t.Fatalf("existing path: %+v", r)
	}
	if gitc(t, repo, "branch", "--list", "task/08-bar") != "" {
		t.Fatal("existing path: a branch was made")
	}

	// The branch exists.
	gitc(t, repo, "branch", "task/08-baz")
	r = rig(t, repo, nil, nil, "task", "start", "08-baz")
	if r.code != 1 || !strings.Contains(r.errOut, "task/08-baz") {
		t.Fatalf("existing branch: %+v", r)
	}
	if exists(filepath.Join(repo, ".worktrees", "repo", "08-baz")) {
		t.Fatal("existing branch: a worktree was made")
	}
}

func TestTaskStartBadSlugNeverRunsGit(t *testing.T) {
	isolate(t)
	notRepo := t.TempDir() // a git call here would fail with "not a git repository"
	for _, slug := range []string{"../x", "a/b", `a\b`, "a:b", "..", "a..b", ""} {
		r := rig(t, notRepo, nil, nil, "task", "start", slug)
		if r.code != 2 || !strings.Contains(r.errOut, "not a task id") {
			t.Errorf("slug %q: %+v", slug, r)
		}
	}
}

// AC1: a marker that cannot be written leaves no worktree and no branch.
func TestTaskStartRemovesWhatItMadeWhenTheMarkerFails(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	old := writeMarker
	writeMarker = func(string, []byte, os.FileMode) error { return os.ErrPermission }
	defer func() { writeMarker = old }()

	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	if r.code != 2 || r.out != "" || !strings.Contains(r.errOut, "marker") {
		t.Fatalf("start: %+v", r)
	}
	if exists(filepath.Join(repo, ".worktrees", "repo", "08-bar")) {
		t.Fatal("the worktree was left behind")
	}
	if gitc(t, repo, "branch", "--list", "task/08-bar") != "" {
		t.Fatal("the branch was left behind")
	}
	if got := gitc(t, repo, "worktree", "list"); strings.Count(got, "\n") != 0 {
		t.Fatalf("worktrees: %s", got)
	}
}

// AC3: worktrees.root.
func TestTaskStartWorktreesRoot(t *testing.T) {
	home := isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	writeTask(t, repo, "08-baz.md")
	writeTask(t, repo, "08-qux.md")

	// Default: .worktrees in the repo (see TestTaskStart). Relative:
	writeGlobalConfig(t, home, `{"worktrees":{"root":"wt"}}`)
	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	if want := filepath.Join(repo, "wt", "repo", "08-bar"); r.code != 0 || !strings.HasPrefix(r.out, "WORKTREE: "+want+"\n") {
		t.Fatalf("relative root: %+v, want %s", r, want)
	}
	// Absolute, as given.
	abs := t.TempDir()
	writeGlobalConfig(t, home, `{"worktrees":{"root":`+jsonString(abs)+`}}`)
	r = rig(t, repo, nil, nil, "task", "start", "08-baz")
	if want := filepath.Join(abs, "repo", "08-baz"); r.code != 0 || !strings.HasPrefix(r.out, "WORKTREE: "+want+"\n") {
		t.Fatalf("absolute root: %+v, want %s", r, want)
	}
	if !exists(filepath.Join(abs, "repo", "08-baz", ".git")) {
		t.Fatal("no worktree at the absolute root")
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// started makes a task worktree through rig and returns its path.
func started(t *testing.T, repo, slug string) string {
	t.Helper()
	writeTask(t, repo, slug+".md")
	if r := rig(t, repo, nil, nil, "task", "start", slug); r.code != 0 {
		t.Fatalf("start %s: %+v", slug, r)
	}
	return filepath.Join(repo, ".worktrees", filepath.Base(repo), slug)
}

// commitIn commits one new file in wt and returns the new head.
func commitIn(t *testing.T, wt, name, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(wt, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, wt, "add", name)
	gitc(t, wt, "commit", "-q", "-m", "work on "+name)
	return gitc(t, wt, "rev-parse", "HEAD")
}

// AC4: the happy path.
func TestTaskFinish(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "a.txt", "a\n")
	before := gitc(t, repo, "rev-parse", "main")

	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	want := "MERGED: task/08-bar @ " + sha[:12] + " -> main\nREMOVED: " + wt + "\n"
	if r.code != 0 || r.out != want || r.errOut != "" {
		t.Fatalf("finish: %+v\nwant out %q", r, want)
	}
	if got := gitc(t, repo, "rev-parse", "main^1"); got != before {
		t.Fatalf("first parent = %s, want %s", got, before)
	}
	if got := gitc(t, repo, "rev-parse", "main^2"); got != sha {
		t.Fatalf("second parent = %s, want %s", got, sha)
	}
	if got, want := gitc(t, repo, "log", "-1", "--format=%s", "main"), "merge 08-bar: task/08-bar @ "+sha[:12]; got != want {
		t.Fatalf("subject = %q, want %q", got, want)
	}
	if exists(wt) {
		t.Fatal("worktree still there")
	}
	if gitc(t, repo, "branch", "--list", "task/08-bar") != "" {
		t.Fatal("branch still there")
	}
	if got := gitc(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Fatalf("main checkout is on %q", got)
	}
}

func TestTaskFinishNameForms(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	for _, tc := range []struct{ slug, arg string }{
		{"08-bar", "task/08-bar"},
		{"09-baz", "09"}, // a unique <id>- prefix
	} {
		wt := started(t, repo, tc.slug)
		sha := commitIn(t, wt, tc.slug+".txt", "x\n")
		r := rig(t, repo, nil, nil, "task", "finish", tc.arg, "--sha", sha)
		if r.code != 0 || !strings.Contains(r.out, "MERGED: task/"+tc.slug+" @ ") {
			t.Fatalf("finish %s: %+v", tc.arg, r)
		}
		wantMsg := "merge " + strings.TrimPrefix(tc.arg, "task/") + ": task/" + tc.slug + " @ " + sha[:12]
		if got := gitc(t, repo, "log", "-1", "--format=%s", "main"); got != wantMsg {
			t.Errorf("subject = %q, want %q", got, wantMsg)
		}
	}
}

func TestTaskFinishJSON(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "a.txt", "a\n")
	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha, "--json")
	var got struct {
		Merged  struct{ Branch, Sha, Base string }
		Removed string
		Kept    *struct{ Worktree, Reason string }
	}
	if err := json.Unmarshal([]byte(r.out), &got); err != nil || r.code != 0 {
		t.Fatalf("%v: %+v", err, r)
	}
	if got.Merged.Branch != "task/08-bar" || got.Merged.Sha != sha || got.Merged.Base != "main" || got.Removed != wt || got.Kept != nil {
		t.Fatalf("json = %+v", got)
	}
}

// C1/C3: finish refuses while the main checkout is in the middle of a bisect
// or a cherry-pick/revert sequence, and changes nothing.
func TestTaskFinishRefusesBisectAndSequencer(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "a.txt", "a\n")
	mainHead := gitc(t, repo, "rev-parse", "main")
	for _, c := range []struct{ name, why string }{{"BISECT_LOG", "bisect"}, {"sequencer", "sequence"}} {
		p := filepath.Join(repo, ".git", c.name)
		var err error
		if c.name == "sequencer" {
			err = os.Mkdir(p, 0o755)
		} else {
			err = os.WriteFile(p, []byte("x\n"), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
		if r.code != 1 || !strings.Contains(r.errOut, c.why) {
			t.Fatalf("%s: %+v", c.name, r)
		}
		if gitc(t, repo, "rev-parse", "main") != mainHead || !exists(wt) {
			t.Fatalf("%s: finish changed something", c.name)
		}
		_ = os.RemoveAll(p)
	}
}

// AC5: every refusal is exit 1 and changes nothing.
func TestTaskFinishRefusals(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "a.txt", "a\n")
	mainHead := gitc(t, repo, "rev-parse", "main")

	unchanged := func(t *testing.T, what string) {
		t.Helper()
		if got := gitc(t, repo, "rev-parse", "main"); got != mainHead {
			t.Fatalf("%s: main moved", what)
		}
		if !exists(wt) || gitc(t, repo, "branch", "--list", "task/08-bar") == "" {
			t.Fatalf("%s: the worktree or branch is gone", what)
		}
	}
	finish := func(args ...string) result {
		return rig(t, repo, nil, nil, append([]string{"task", "finish"}, args...)...)
	}

	// Dirty worktree.
	if err := os.WriteFile(filepath.Join(wt, "dirty"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := finish("08-bar", "--sha", sha); r.code != 1 || !strings.Contains(r.errOut, "uncommitted") {
		t.Fatalf("dirty: %+v", r)
	}
	unchanged(t, "dirty")
	_ = os.Remove(filepath.Join(wt, "dirty"))

	// A sha that is not a commit.
	for _, bad := range []string{"deadbeefdeadbeef", "--all", ""} {
		if r := finish("08-bar", "--sha", bad); r.code != 2 {
			t.Fatalf("sha %q: %+v", bad, r)
		}
	}
	// AC1-AC3: only a full commit id is accepted; nothing is merged.
	for _, bad := range []string{"task/08-bar", "HEAD", sha[:12], strings.ToUpper(sha)} {
		r := finish("08-bar", "--sha", bad)
		if r.code != 2 || !strings.Contains(r.errOut, "full commit id") {
			t.Fatalf("sha %q: %+v", bad, r)
		}
		unchanged(t, "sha "+bad)
	}
	// AC6: a full id that is no object.
	if r := finish("08-bar", "--sha", strings.Repeat("deadbeef", 5)); r.code != 1 || !strings.Contains(r.errOut, "not a commit") {
		t.Fatalf("unknown sha: %+v", r)
	}
	unchanged(t, "unknown sha")

	// The branch head is not the sha.
	if r := finish("08-bar", "--sha", mainHead); r.code != 1 || !strings.Contains(r.errOut, "untested") {
		t.Fatalf("head != sha: %+v", r)
	}
	unchanged(t, "head != sha")

	// No such worktree.
	if r := finish("99-none", "--sha", sha); r.code != 1 {
		t.Fatalf("no worktree: %+v", r)
	}
	unchanged(t, "no worktree")
}

// AC5.
func TestFullCommitID(t *testing.T) {
	h := strings.Repeat("a1", 32)
	for _, tc := range []struct {
		s    string
		want bool
	}{
		{h[:40], true},
		{h, true},
		{h[:39], false},
		{h[:41], false},
		{h[:63], false},
		{h + "a", false},
		{strings.ToUpper(h[:40]), false},
		{h[:39] + "g", false},
		{"", false},
	} {
		if got := fullCommitID(tc.s); got != tc.want {
			t.Errorf("fullCommitID(%q) = %v, want %v", tc.s, got, tc.want)
		}
	}
}

func TestTaskFinishAmbiguousPrefix(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	a := started(t, repo, "08-a")
	b := started(t, repo, "08-b")
	sha := commitIn(t, a, "a.txt", "a\n")
	mainHead := gitc(t, repo, "rev-parse", "main")
	r := rig(t, repo, nil, nil, "task", "finish", "08", "--sha", sha)
	if r.code != 1 || !strings.Contains(r.errOut, a) || !strings.Contains(r.errOut, b) {
		t.Fatalf("ambiguous: %+v", r)
	}
	if gitc(t, repo, "rev-parse", "main") != mainHead || !exists(a) || !exists(b) {
		t.Fatal("ambiguous prefix changed something")
	}
	// An exact name wins over a prefix match.
	if r := rig(t, repo, nil, nil, "task", "finish", "08-a", "--sha", sha); r.code != 0 {
		t.Fatalf("exact: %+v", r)
	}
}

func TestTaskFinishConflictIsAborted(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "f.txt", "branch\n")
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, repo, "add", "f.txt")
	gitc(t, repo, "commit", "-q", "-m", "main change")
	mainHead := gitc(t, repo, "rev-parse", "main")

	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	if r.code != 1 || !strings.Contains(r.errOut, "conflict") || r.out != "" {
		t.Fatalf("conflict: %+v", r)
	}
	if gitc(t, repo, "rev-parse", "main") != mainHead {
		t.Fatal("main moved")
	}
	if out := gitc(t, repo, "status", "--porcelain", "--untracked-files=no"); out != "" {
		t.Fatalf("main checkout left dirty: %q", out)
	}
	if !exists(wt) || gitc(t, repo, "branch", "--list", "task/08-bar") == "" {
		t.Fatal("worktree or branch removed")
	}
}

// AC6: a worktree that will not go is kept, after a merge that happened.
func TestTaskFinishKeepsALockedWorktree(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "a.txt", "a\n")
	gitc(t, repo, "worktree", "lock", wt)

	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	head := "MERGED: task/08-bar @ " + sha[:12] + " -> main\nKEPT:   " + wt + " (worktree remove failed: "
	tail := "; close programs using it, then git worktree remove " + wt + ")\n"
	if r.code != 0 || !strings.HasPrefix(r.out, head) || !strings.HasSuffix(r.out, tail) || !strings.Contains(r.out, "locked") {
		t.Fatalf("finish: %+v", r)
	}
	if strings.Count(r.out, "\n") != 2 {
		t.Fatalf("reason spans lines: %q", r.out)
	}
	if got := gitc(t, repo, "rev-parse", "main^2"); got != sha {
		t.Fatal("not merged")
	}
	if !exists(wt) || gitc(t, repo, "branch", "--list", "task/08-bar") == "" {
		t.Fatal("worktree or branch removed")
	}
}

func TestTaskFinishKeptJSON(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "a.txt", "a\n")
	gitc(t, repo, "worktree", "lock", wt)
	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha, "--json")
	var got struct {
		Merged  struct{ Branch string }
		Removed string
		Kept    *struct{ Worktree, Reason string }
	}
	if err := json.Unmarshal([]byte(r.out), &got); err != nil || r.code != 0 {
		t.Fatalf("%v: %+v", err, r)
	}
	if got.Merged.Branch != "task/08-bar" || got.Removed != "" || got.Kept == nil || got.Kept.Worktree != wt || !strings.Contains(got.Kept.Reason, "locked") {
		t.Fatalf("json = %+v", got)
	}
}

// The branch moves after the merge starts: the merge is reported, the extra
// commit is not merged, and both worktree and branch stay.
func TestTaskFinishKeepsABranchThatMoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the post-merge hook is a /bin/sh script")
	}
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "a.txt", "a\n")
	hook := "#!/bin/sh\nunset GIT_DIR GIT_INDEX_FILE GIT_WORK_TREE\ngit -C '" + wt + "' commit -q --allow-empty -m moved\n"
	hookPath := filepath.Join(repo, ".git", "hooks", "post-merge")
	if err := os.WriteFile(hookPath, []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	want := "MERGED: task/08-bar @ " + sha[:12] + " -> main\nKEPT:   " + wt + " (branch moved during the merge; its new commits are not merged)\n"
	if r.code != 0 || r.out != want {
		t.Fatalf("finish: %+v\nwant %q", r, want)
	}
	if !exists(wt) || gitc(t, repo, "rev-parse", "task/08-bar") == sha {
		t.Fatal("the worktree is gone or the branch did not move")
	}
}

// F1: a worktree add that git half-completes (the post-checkout hook fails
// after the branch and worktree exist) is rolled back, never left unguarded.
func TestTaskStartRollsBackWhenWorktreeAddFailsAfterGitMadeIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a /bin/sh hook")
	}
	isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	if r.code != 2 || r.out != "" {
		t.Fatalf("start: %+v", r)
	}
	if exists(filepath.Join(repo, ".worktrees", "repo", "08-bar")) {
		t.Fatal("the worktree was left behind")
	}
	if gitc(t, repo, "branch", "--list", "task/08-bar") != "" {
		t.Fatal("the branch was left behind")
	}
	if got := gitc(t, repo, "worktree", "list"); strings.Count(got, "\n") != 0 {
		t.Fatalf("worktrees: %s", got)
	}
}

// F3: a project file cannot send worktrees outside the checkout.
func TestTaskStartRefusesAProjectRootOutsideTheCheckout(t *testing.T) {
	home := isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	outside := filepath.Join(t.TempDir(), "x")
	for _, v := range []string{"../../x", outside} {
		if err := os.MkdirAll(filepath.Join(repo, ".rig"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, ".rig", "config.json"), []byte(`{"worktrees":{"root":`+jsonString(v)+`}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		r := rig(t, repo, nil, nil, "task", "start", "08-bar")
		if r.code != 2 || r.out != "" || !strings.Contains(r.errOut, filepath.Join(repo, ".rig", "config.json")) {
			t.Fatalf("root %q: %+v", v, r)
		}
		if gitc(t, repo, "branch", "--list", "task/08-bar") != "" || exists(outside) || exists(filepath.Join(repo, "..", "..", "x")) {
			t.Fatalf("root %q: something was created", v)
		}
	}
	// The same absolute path from the user's own global file is honoured.
	_ = os.Remove(filepath.Join(repo, ".rig", "config.json"))
	writeGlobalConfig(t, home, `{"worktrees":{"root":`+jsonString(outside)+`}}`)
	if r := rig(t, repo, nil, nil, "task", "start", "08-bar"); r.code != 0 {
		t.Fatalf("global absolute root: %+v", r)
	}
}

// G1: a start that loses the race for the same slug must not undo the winner.
func TestTaskStartLosingARaceLeavesTheWinnersWorktreeAndBranch(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	wt := filepath.Join(repo, ".worktrees", "repo", "08-bar")
	beforeWorktreeAdd = func() {
		beforeWorktreeAdd = func() {}
		gitc(t, repo, "worktree", "add", "-q", "-b", "task/08-bar", wt, "main")
	}
	t.Cleanup(func() { beforeWorktreeAdd = func() {} })

	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	if r.code != 2 {
		t.Fatalf("start: %+v", r)
	}
	if !exists(wt) || gitc(t, repo, "branch", "--list", "task/08-bar") == "" {
		t.Fatalf("the winner's worktree or branch was removed: %+v", r)
	}
	if strings.Contains(r.errOut, "removed again") {
		t.Fatalf("message claims a removal: %s", r.errOut)
	}
}

// G2: a project root that reaches outside through a symlink is refused.
func TestTaskStartRefusesAProjectRootThroughASymlink(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, "wt")); err != nil {
		t.Skipf("cannot make symlinks: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".rig"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".rig", "config.json"), []byte(`{"worktrees":{"root":"wt"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	if r.code != 2 || r.out != "" {
		t.Fatalf("start: %+v", r)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Fatalf("something was created outside: %v", ents)
	}
	if gitc(t, repo, "branch", "--list", "task/08-bar") != "" {
		t.Fatal("the branch was created")
	}
}

// G3: the rollback message states only what it removed.
func TestRollBackMessageStatesOnlyWhatItRemoved(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	g := git.Repo{Dir: repo}
	cause := errors.New("boom")
	if got := rollBack(context.Background(), g, filepath.Join(repo, "nope"), "task/none", "main", false, false, cause); strings.Contains(got, "removed again") {
		t.Fatalf("nothing was removed, but: %s", got)
	}
}

// finishDirtyEnv starts a task with one commit and returns what finish needs.
func finishDirtyEnv(t *testing.T) (repo, wt, sha string) {
	t.Helper()
	isolate(t)
	repo, _ = newRepo(t)
	wt = started(t, repo, "08-bar")
	sha = commitIn(t, wt, "a.txt", "a\n")
	return repo, wt, sha
}

// A tracked edit in the main checkout refuses finish before any checkout or merge.
func TestTaskFinishRefusesATrackedEditInTheMainCheckout(t *testing.T) {
	repo, wt, sha := finishDirtyEnv(t)
	files := strings.Fields(gitc(t, repo, "ls-files"))
	if len(files) == 0 {
		t.Fatal("no tracked file")
	}
	edited := filepath.Join(repo, files[0])
	if err := os.WriteFile(edited, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	head := gitc(t, repo, "rev-parse", "HEAD")
	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	if r.code != 1 || !strings.Contains(r.errOut, "uncommitted") {
		t.Fatalf("finish: %+v", r)
	}
	if got := gitc(t, repo, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD moved: %s -> %s", head, got)
	}
	if b, err := os.ReadFile(edited); err != nil || string(b) != "edited\n" {
		t.Fatalf("edit lost: %q %v", b, err)
	}
	if !exists(wt) || gitc(t, repo, "branch", "--list", "task/08-bar") == "" {
		t.Fatal("worktree or branch removed")
	}
}

// 051 item 6: a cherry-pick (a file) and a rebase (a directory) in progress in
// the main checkout refuse finish too, and change nothing.
func TestTaskFinishRefusesCherryPickAndRebase(t *testing.T) {
	for _, name := range []string{"CHERRY_PICK_HEAD", "rebase-merge"} {
		repo, wt, sha := finishDirtyEnv(t)
		p := filepath.Join(repo, ".git", name)
		var err error
		if name == "rebase-merge" {
			err = os.Mkdir(p, 0o755)
		} else {
			err = os.WriteFile(p, []byte(gitc(t, repo, "rev-parse", "HEAD")+"\n"), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
		if r.code != 1 || !strings.Contains(r.errOut, "in progress") {
			t.Fatalf("%s: finish: %+v", name, r)
		}
		if !exists(p) || !exists(wt) {
			t.Fatalf("%s: state changed", name)
		}
	}
}

// A merge in progress in the main checkout refuses finish; an untracked file does not.
func TestTaskFinishRefusesAnOperationInProgress(t *testing.T) {
	repo, wt, sha := finishDirtyEnv(t)
	mh := filepath.Join(repo, ".git", "MERGE_HEAD")
	if err := os.WriteFile(mh, []byte(gitc(t, repo, "rev-parse", "HEAD")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	if r.code != 1 || !strings.Contains(r.errOut, "in progress") {
		t.Fatalf("finish: %+v", r)
	}
	if !exists(mh) || !exists(wt) {
		t.Fatal("state changed")
	}
	if err := os.Remove(mh); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("u\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha); r.code != 0 {
		t.Fatalf("untracked file blocked finish: %+v", r)
	}
}

// advanceOrigin pushes a new commit to origin from a second clone and returns its sha.
func advanceOrigin(t *testing.T, repo, remote string) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	gitc(t, repo, "clone", "-q", remote, other)
	_ = os.WriteFile(filepath.Join(other, "o.txt"), []byte("o\n"), 0o644)
	gitc(t, other, "add", ".")
	gitc(t, other, "commit", "-q", "-m", "origin")
	gitc(t, other, "push", "-q", "origin", "main")
	return gitc(t, other, "rev-parse", "HEAD")
}

func localCommit(t *testing.T, repo string) string {
	t.Helper()
	_ = os.WriteFile(filepath.Join(repo, "l.txt"), []byte("l\n"), 0o644)
	gitc(t, repo, "add", ".")
	gitc(t, repo, "commit", "-q", "-m", "local")
	return gitc(t, repo, "rev-parse", "HEAD")
}

// AC3
func TestTaskStartFromOriginWhenOriginIsAhead(t *testing.T) {
	isolate(t)
	repo, remote := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	want := advanceOrigin(t, repo, remote)
	r := rig(t, repo, nil, nil, "task", "start", "08-bar", "--json")
	var got map[string]string
	if err := json.Unmarshal([]byte(r.out), &got); r.code != 0 || err != nil {
		t.Fatalf("start: %+v %v", r, err)
	}
	wt := got["worktree"]
	if h := gitc(t, wt, "rev-parse", "HEAD"); h != want || got["baseSha"] != want {
		t.Fatalf("HEAD %s baseSha %s, want %s", h, got["baseSha"], want)
	}
}

func TestTaskStartLabelOriginAhead(t *testing.T) {
	isolate(t)
	repo, remote := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	want := advanceOrigin(t, repo, remote)
	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	line := "BASE:     main @ " + want[:7] + " (origin/main)\n"
	if r.code != 0 || !strings.Contains(r.out, line) || strings.Count(r.out, "\n") != 4 {
		t.Fatalf("start: %+v want %q", r, line)
	}
}

// AC4
func TestTaskStartFromLocalWhenLocalIsAhead(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	want := localCommit(t, repo)
	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	wt := filepath.Join(repo, ".worktrees", "repo", "08-bar")
	if r.code != 0 || !strings.Contains(r.out, "BASE:     main @ "+want[:7]+" (local)\n") || r.errOut != "" {
		t.Fatalf("start: %+v", r)
	}
	if h := gitc(t, wt, "rev-parse", "HEAD"); h != want {
		t.Fatalf("HEAD %s, want %s", h, want)
	}
}

// AC5
func TestTaskStartDivergedUsesLocalAndSaysSo(t *testing.T) {
	isolate(t)
	repo, remote := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	advanceOrigin(t, repo, remote)
	want := localCommit(t, repo)
	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	wt := filepath.Join(repo, ".worktrees", "repo", "08-bar")
	if r.code != 0 || !strings.Contains(r.out, "(local)\n") || strings.Count(r.errOut, "\n") != 1 || !strings.Contains(r.errOut, "diverged") {
		t.Fatalf("start: %+v", r)
	}
	if h := gitc(t, wt, "rev-parse", "HEAD"); h != want {
		t.Fatalf("HEAD %s, want %s", h, want)
	}
}

// AC6
func TestTaskStartMarkerFailureAfterOriginStartRemovesTheBranch(t *testing.T) {
	isolate(t)
	repo, remote := newRepo(t)
	writeTask(t, repo, "08-bar.md")
	advanceOrigin(t, repo, remote)
	old := writeMarker
	writeMarker = func(string, []byte, os.FileMode) error { return os.ErrPermission }
	defer func() { writeMarker = old }()
	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	if r.code != 2 || strings.Contains(r.errOut, "left") {
		t.Fatalf("start: %+v", r)
	}
	if gitc(t, repo, "branch", "--list", "task/08-bar") != "" {
		t.Fatal("the branch was left behind")
	}
}

// A repo with no origin and no default branch, at a detached HEAD, starts from
// that commit and labels it HEAD.
func TestTaskStartFromADetachedHead(t *testing.T) {
	isolate(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	gitc(t, root, "init", "-q", "-b", "work", repo)
	writeTask(t, repo, "08-bar.md")
	gitc(t, repo, "add", ".")
	gitc(t, repo, "commit", "-q", "-m", "first")
	sha := gitc(t, repo, "rev-parse", "HEAD")
	gitc(t, repo, "checkout", "-q", "--detach")

	r := rig(t, repo, nil, nil, "task", "start", "08-bar")
	line := "BASE:     HEAD @ " + sha[:7] + " (HEAD)\n"
	if r.code != 0 || !strings.Contains(r.out, line) {
		t.Fatalf("start: %+v want %q", r, line)
	}
	wt := filepath.Join(repo, ".worktrees", "repo", "08-bar")
	if h := gitc(t, wt, "rev-parse", "HEAD"); h != sha {
		t.Fatalf("worktree HEAD %s, want %s", h, sha)
	}

	gitc(t, repo, "worktree", "remove", "--force", wt)
	gitc(t, repo, "branch", "-D", "task/08-bar")
	r = rig(t, repo, nil, nil, "task", "start", "08-bar", "--json")
	var got map[string]string
	if err := json.Unmarshal([]byte(r.out), &got); r.code != 0 || err != nil || got["baseSha"] != sha {
		t.Fatalf("json start: %+v %v want baseSha %s", r, err, sha)
	}
}

// startWorkflowEnv points RIG_WORKFLOW at the review-loop fixture with a string spec
// field added, and returns the env for rig.
func startWorkflowEnv(t *testing.T) map[string]string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "internal", "workflow", "testdata", "review-loop.json"))
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(src), `"depends":`, `"spec": { "type": "string" }, "depends":`, 1)
	p := filepath.Join(t.TempDir(), "wf.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return map[string]string{"RIG_WORKFLOW": p}
}

func markerOf(t *testing.T, wt string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(gitc(t, wt, "rev-parse", "--absolute-git-dir"), "kit-task"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func newStoreTask(t *testing.T, repo string, env map[string]string, slug string, fields ...string) {
	t.Helper()
	args := []string{"task", "new", "--slug", slug, "--title", "t"}
	for _, f := range fields {
		args = append(args, "--field", f)
	}
	if r := rig(t, repo, nil, env, args...); r.code != 0 {
		t.Fatalf("task new: %+v", r)
	}
}

// AC1, AC2.
func TestTaskStartStoreTask(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	env := startWorkflowEnv(t)
	newStoreTask(t, repo, env, "store-only", "owns=src/**")
	var shown struct{ Branch string }
	r := rig(t, repo, nil, env, "task", "show", "store-only", "--format", "json")
	if err := json.Unmarshal([]byte(r.out), &shown); err != nil || shown.Branch == "" {
		t.Fatalf("show: %+v %v", r, err)
	}

	r = rig(t, repo, nil, env, "task", "start", "store-only")
	wt := filepath.Join(repo, ".worktrees", "repo", "store-only")
	if r.code != 0 || !strings.Contains(r.out, "BRANCH:   "+shown.Branch+"\n") {
		t.Fatalf("start: %+v want branch %s", r, shown.Branch)
	}
	if shown.Branch == "task/store-only" {
		t.Fatalf("branch is the slug form: %s", shown.Branch)
	}
	if got := gitc(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); got != shown.Branch {
		t.Fatalf("worktree branch = %q", got)
	}
	m := markerOf(t, wt)
	b, err := os.ReadFile(filepath.FromSlash(m))
	if err != nil || !strings.Contains(string(b), "**Owns:**\n- src/**\n") {
		t.Fatalf("generated file %s: %q %v", m, b, err)
	}
	if out := gitc(t, wt, "status", "--porcelain"); out != "" {
		t.Fatalf("status: %q", out)
	}
}

// AC3: after a start, the short id names the same branch, which is now taken.
func TestTaskStartStoreTaskShortIDSameBranch(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	env := startWorkflowEnv(t)
	newStoreTask(t, repo, env, "store-only", "owns=src/**")
	var shown struct{ Short string }
	r := rig(t, repo, nil, env, "task", "show", "store-only", "--format", "json")
	if err := json.Unmarshal([]byte(r.out), &shown); err != nil {
		t.Fatal(err)
	}
	if r = rig(t, repo, nil, env, "task", "start", "store-only"); r.code != 0 {
		t.Fatalf("start: %+v", r)
	}
	r = rig(t, repo, nil, env, "task", "start", shown.Short)
	if r.code != 1 || !strings.Contains(r.errOut, "already exists") {
		t.Fatalf("start by short id: %+v", r)
	}
}

// AC7.
func TestTaskFinishStoreTask(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	env := startWorkflowEnv(t)
	newStoreTask(t, repo, env, "store-only", "owns=src/**")
	if r := rig(t, repo, nil, env, "task", "start", "store-only"); r.code != 0 {
		t.Fatalf("start: %+v", r)
	}
	wt := filepath.Join(repo, ".worktrees", "repo", "store-only")
	sha := commitIn(t, wt, "a.txt", "a\n")
	r := rig(t, repo, nil, env, "task", "finish", "store-only", "--sha", sha)
	if r.code != 0 || exists(wt) {
		t.Fatalf("finish: %+v", r)
	}
}

// AC3: ULID and short id start the same branch and worktree path.
func TestTaskStartStoreTaskByIDs(t *testing.T) {
	isolate(t)
	env := startWorkflowEnv(t)
	var branches []string
	for _, ref := range []string{"ulid", "short"} {
		repo, _ := newRepo(t)
		newStoreTask(t, repo, env, "same", "owns=src/**")
		var shown struct{ ID, Short, Branch string }
		r := rig(t, repo, nil, env, "task", "show", "same", "--format", "json")
		if err := json.Unmarshal([]byte(r.out), &shown); err != nil {
			t.Fatal(err)
		}
		h := shown.Short
		if ref == "ulid" {
			h = shown.ID
		}
		if r = rig(t, repo, nil, env, "task", "start", h); r.code != 0 {
			t.Fatalf("start %s: %+v", h, r)
		}
		wt := filepath.Join(repo, ".worktrees", "repo", "same")
		if !exists(wt) {
			t.Fatalf("no worktree for %s", h)
		}
		got := gitc(t, wt, "rev-parse", "--abbrev-ref", "HEAD")
		if got != shown.Branch {
			t.Fatalf("start %s: branch = %q, task show prints %q", h, got, shown.Branch)
		}
		branches = append(branches, got)
	}
	// The short id is derived from the ULID, so only its suffix is the same
	// across two repositories; both branches are task/<short>-same.
	for _, b := range branches {
		if !strings.HasPrefix(b, "task/") || !strings.HasSuffix(b, "-same") || b == "task/same" {
			t.Fatalf("branch = %q", b)
		}
	}
}

// AC4.
func TestTaskStartStoreTaskSpec(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	env := startWorkflowEnv(t)
	writeTask(t, repo, "the-spec.md")
	newStoreTask(t, repo, env, "has-spec", "spec=docs/plan/tasks/the-spec.md")
	r := rig(t, repo, nil, env, "task", "start", "has-spec")
	wt := filepath.Join(repo, ".worktrees", "repo", "has-spec")
	if r.code != 0 || markerOf(t, wt) != filepath.ToSlash(taskPath(repo, "the-spec")) {
		t.Fatalf("spec start: %+v marker %q", r, markerOf(t, wt))
	}

	newStoreTask(t, repo, env, "has-both", "spec=docs/plan/tasks/the-spec.md")
	other := filepath.Join(t.TempDir(), "x.md")
	if err := os.WriteFile(other, []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = rig(t, repo, nil, env, "task", "start", "has-both", "--task-file", other)
	if r.code != 0 || markerOf(t, filepath.Join(repo, ".worktrees", "repo", "has-both")) != filepath.ToSlash(other) {
		t.Fatalf("override start: %+v", r)
	}
}

// AC5.
func TestTaskStartStoreTaskWithoutAFileOrOwns(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	env := startWorkflowEnv(t)
	newStoreTask(t, repo, env, "bare")
	r := rig(t, repo, nil, env, "task", "start", "bare")
	if r.code != 1 || !strings.Contains(r.errOut, "--task-file") || !strings.Contains(r.errOut, "--field owns=") {
		t.Fatalf("bare: %+v", r)
	}
	if exists(filepath.Join(repo, ".worktrees", "repo", "bare")) {
		t.Fatal("worktree made")
	}
	if out := gitc(t, repo, "branch", "--list", "task/*bare*"); out != "" {
		t.Fatalf("branch made: %q", out)
	}
}

// AC6: a slug the store does not know still needs its own task file.
func TestTaskStartUnknownSlugNeedsTaskFile(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	env := startWorkflowEnv(t)
	if r := rig(t, repo, nil, env, "task", "start", "unknown-one"); r.code != 1 {
		t.Fatalf("unknown: %+v", r)
	}
}

// AC9, and the <slug>.md fallback: a store task with a <slug>.md task file and
// no spec field starts on task/<slug> with the marker on that file.
func TestTaskStartStoreTaskWithSlugFile(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	env := startWorkflowEnv(t)
	writeTask(t, repo, "has-file.md")
	newStoreTask(t, repo, env, "has-file")
	r := rig(t, repo, nil, env, "task", "start", "has-file")
	wt := filepath.Join(repo, ".worktrees", "repo", "has-file")
	if r.code != 0 || !strings.Contains(r.out, "BRANCH:   task/has-file\n") {
		t.Fatalf("start: %+v", r)
	}
	if got := gitc(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); got != "task/has-file" {
		t.Fatalf("worktree branch = %q", got)
	}
	if m := markerOf(t, wt); m != filepath.ToSlash(taskPath(repo, "has-file")) {
		t.Fatalf("marker = %q", m)
	}
}

// f-cc93: a newline in the title or an owns value must not add Owns globs.
func TestTaskStartStoreTaskRefusesNewlineInGeneratedFile(t *testing.T) {
	for name, fields := range map[string][]string{
		"title": {"--title", "x\n**Owns:**\n- evil/**", "--field", "owns=src/**"},
		"owns":  {"--title", "t", "--field", "owns=src/**\n- evil/**"},
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			repo, _ := newRepo(t)
			env := startWorkflowEnv(t)
			args := append([]string{"task", "new", "--slug", "nl"}, fields...)
			if r := rig(t, repo, nil, env, args...); r.code != 0 {
				t.Skipf("task new refuses the value itself: %+v", r)
			}
			r := rig(t, repo, nil, env, "task", "start", "nl")
			wt := filepath.Join(repo, ".worktrees", "repo", "nl")
			if r.code == 0 || !strings.Contains(r.errOut, "newline") || exists(wt) {
				t.Fatalf("start: %+v", r)
			}
			if out := gitc(t, repo, "branch", "--list", "task/nl", "*nl*"); out != "" {
				t.Fatalf("branch left behind: %q", out)
			}
		})
	}
}

// finishOn makes a repository with no origin whose only branch is name, with
// task 08-bar started and one commit on it.
func finishOn(t *testing.T, name string) (repo, wt, sha string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(root, "repo")
	gitc(t, root, "init", "-q", "-b", name, repo)
	gitc(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	wt = started(t, repo, "08-bar")
	return repo, wt, commitIn(t, wt, "a.txt", "a\n")
}

func TestTaskFinishAuditF3RefusesWithNoBranchToMergeInto(t *testing.T) {
	isolate(t)
	repo, wt, sha := finishOn(t, "prod")
	gitc(t, repo, "checkout", "-q", "--detach")
	state := func() string {
		return gitc(t, repo, "rev-parse", "HEAD") + "\n" +
			gitc(t, repo, "rev-parse", "--symbolic-full-name", "HEAD") + "\n" +
			gitc(t, repo, "for-each-ref") + "\n" +
			gitc(t, repo, "worktree", "list", "--porcelain")
	}
	before := state()

	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	if r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "on no branch") || !strings.Contains(r.errOut, "no default branch to merge into") {
		t.Fatalf("finish: %+v", r)
	}
	if got := state(); got != before {
		t.Fatalf("finish changed the repository:\n%s\nwas:\n%s", got, before)
	}
	if !exists(wt) {
		t.Fatal("worktree removed")
	}
}

func TestTaskFinishAuditF4PushedThenOneMoreCommit(t *testing.T) {
	isolate(t)
	repo, remote := newRepo(t)
	wt := started(t, repo, "08-bar")
	pushed := commitIn(t, wt, "a.txt", "a\n")
	gitc(t, wt, "push", "-q", "-u", "origin", "task/08-bar")
	sha := commitIn(t, wt, "b.txt", "b\n")

	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	want := "MERGED: task/08-bar @ " + sha[:12] + " -> main\nREMOVED: " + wt + "\n"
	if r.code != 0 || r.out != want || r.errOut != "" {
		t.Fatalf("finish: %+v\nwant out %q", r, want)
	}
	if got := gitc(t, repo, "rev-parse", "main^2"); got != sha {
		t.Fatalf("merged %s, want %s", got, sha)
	}
	if exists(wt) || gitc(t, repo, "branch", "--list", "task/08-bar") != "" {
		t.Fatal("worktree or branch still there")
	}
	if got := gitc(t, remote, "rev-parse", "refs/heads/task/08-bar"); got != pushed {
		t.Fatalf("remote branch = %s, want %s", got, pushed)
	}
	if got := gitc(t, repo, "config", "--default", "", "--get", "branch.task/08-bar.remote") +
		gitc(t, repo, "config", "--default", "", "--get", "branch.task/08-bar.merge"); got != "" {
		t.Fatalf("branch config left: %q", got)
	}
}

// A detached main checkout still has somewhere to merge when a default branch
// exists, and a checkout on the only branch merges into it.
func TestTaskFinishPicksTheBranchToMergeInto(t *testing.T) {
	isolate(t)
	for _, tc := range []struct {
		branch string
		detach bool
	}{{"main", true}, {"prod", false}} {
		repo, _, sha := finishOn(t, tc.branch)
		if tc.detach {
			gitc(t, repo, "checkout", "-q", "--detach")
		}
		r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
		if r.code != 0 || !strings.Contains(r.out, " -> "+tc.branch+"\n") {
			t.Fatalf("%s: %+v", tc.branch, r)
		}
		if got := gitc(t, repo, "rev-parse", tc.branch+"^2"); got != sha {
			t.Fatalf("%s: merged %s, want %s", tc.branch, got, sha)
		}
	}
}

// A tag named like the base must not take the merge off the branch.
func TestTaskFinishWithATagNamedLikeTheBase(t *testing.T) {
	isolate(t)
	repo, _, sha := finishOn(t, "prod")
	gitc(t, repo, "tag", "prod")

	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	if r.code != 0 || !strings.Contains(r.out, " -> prod\n") {
		t.Fatalf("finish: %+v", r)
	}
	if got := gitc(t, repo, "rev-parse", "refs/heads/prod^2"); got != sha {
		t.Fatalf("merged %s, want %s", got, sha)
	}
}

// With no local base branch, a tag of that name is not a place to merge into.
func TestTaskFinishRefusesATagWhereTheBaseBranchIsMissing(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	wt := started(t, repo, "08-bar")
	sha := commitIn(t, wt, "a.txt", "a\n")
	gitc(t, repo, "remote", "set-head", "origin", "main")
	gitc(t, repo, "checkout", "-q", "--detach")
	gitc(t, repo, "branch", "-q", "-D", "main")
	gitc(t, repo, "tag", "main")
	state := func() string {
		return gitc(t, repo, "rev-parse", "HEAD") + "\n" +
			gitc(t, repo, "rev-parse", "--symbolic-full-name", "HEAD") + "\n" +
			gitc(t, repo, "for-each-ref") + "\n" +
			gitc(t, repo, "worktree", "list", "--porcelain")
	}
	before := state()

	r := rig(t, repo, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	if r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "cannot switch the main checkout to main") {
		t.Fatalf("finish: %+v", r)
	}
	if got := state(); got != before {
		t.Fatalf("finish changed the repository:\n%s\nwas:\n%s", got, before)
	}
}

// bareLayout makes a bare repository with two linked worktrees: main, on the
// default branch and holding the task file 08-bar.md, and other.
func bareLayout(t *testing.T) (bare, main, other string) {
	t.Helper()
	return bareLayoutAt(t, "bare.git")
}

// bareLayoutAt is bareLayout with the bare directory at dir below the root.
func bareLayoutAt(t *testing.T, dir string) (bare, main, other string) {
	t.Helper()
	isolate(t)
	src, _ := newRepo(t)
	root := filepath.Dir(src)
	bare, main, other = filepath.Join(root, dir), filepath.Join(root, "main"), filepath.Join(root, "other")
	gitc(t, root, "clone", "-q", "--bare", src, bare)
	gitc(t, bare, "worktree", "add", "-q", main, "main")
	gitc(t, bare, "worktree", "add", "-q", "-b", "other", other)
	writeTask(t, main, "08-bar.md")
	return bare, main, other
}

// bareTask adds task 08-bar's worktree by hand and commits in it.
func bareTask(t *testing.T, bare, main string) (wt, sha string) {
	t.Helper()
	wt = filepath.Join(main, ".worktrees", "main", "08-bar")
	gitc(t, bare, "worktree", "add", "-q", "-b", "task/08-bar", wt, "main")
	return wt, commitIn(t, wt, "new.txt", "x\n")
}

// bareState is everything a refusal must leave alone.
func bareState(t *testing.T, wt string) string {
	t.Helper()
	return gitc(t, wt, "for-each-ref") + "\n" + gitc(t, wt, "worktree", "list", "--porcelain")
}

func TestAuditF5StartInABareLayout(t *testing.T) { bothSettings(t, auditStartInABareLayout) }

func auditStartInABareLayout(t *testing.T, setting func()) {
	t.Helper()
	bare, main, other := bareLayout(t)
	setting()
	// The config is read from the main worktree.
	if r := rig(t, main, nil, nil, "config", "set", "worktrees.root", "trees", "--local"); r.code != 0 {
		t.Fatalf("config set: %+v", r)
	}
	before, err := os.ReadDir(bare)
	if err != nil {
		t.Fatal(err)
	}

	r := rig(t, other, nil, nil, "task", "start", "08-bar")
	wt := filepath.Join(main, "trees", "main", "08-bar")
	tf := filepath.ToSlash(taskPath(main, "08-bar"))
	if r.code != 0 || !strings.Contains(r.out, "WORKTREE: "+wt+"\n") || !strings.Contains(r.out, "enforced from "+tf+"\n") {
		t.Fatalf("start: %+v\nwant worktree %s", r, wt)
	}
	if got := gitc(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); got != "task/08-bar" {
		t.Fatalf("worktree branch = %q", got)
	}
	after, err := os.ReadDir(bare)
	if err != nil {
		t.Fatal(err)
	}
	own := map[string]bool{"FETCH_HEAD": true, "logs": true, "worktrees": true} // git's data
	for _, e := range before {
		own[e.Name()] = true
	}
	for _, e := range after {
		if !own[e.Name()] {
			t.Errorf("written inside the bare directory: %s", e.Name())
		}
	}
}

func TestAuditF5FinishInABareLayout(t *testing.T) { bothSettings(t, auditFinishInABareLayout) }

func auditFinishInABareLayout(t *testing.T, setting func()) {
	t.Helper()
	bare, main, other := bareLayout(t)
	wt, sha := bareTask(t, bare, main)
	setting()

	r := rig(t, other, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	want := "MERGED: task/08-bar @ " + short(sha) + " -> main\nREMOVED: " + wt + "\n"
	if r.code != 0 || r.out != want {
		t.Fatalf("finish: %+v\nwant out %q", r, want)
	}
	if got := gitc(t, main, "rev-parse", "HEAD^2"); got != sha {
		t.Fatalf("main HEAD^2 = %s, want %s", got, sha)
	}
	if exists(wt) || gitc(t, main, "branch", "--list", "task/08-bar") != "" {
		t.Fatal("the worktree or branch is still there")
	}
}

func TestAuditF5FinishRefusesABusyMainWorktree(t *testing.T) {
	bothSettings(t, auditFinishRefusesABusyMainWorktree)
}

func auditFinishRefusesABusyMainWorktree(t *testing.T, setting func()) {
	t.Helper()
	bare, main, other := bareLayout(t)
	_, sha := bareTask(t, bare, main)
	setting()
	mustWrite(t, filepath.Join(main, "docs", "plan", "tasks", "07-foo.md"), "changed\n")
	before := bareState(t, other)

	r := rig(t, other, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	if r.code != 1 || !strings.Contains(r.errOut, "main has uncommitted changes") {
		t.Fatalf("dirty: %+v", r)
	}
	gitc(t, main, "checkout", "-q", "docs/plan/tasks/07-foo.md")
	gitc(t, main, "merge", "-q", "--no-ff", "--no-commit", "task/08-bar")
	r = rig(t, other, nil, nil, "task", "finish", "08-bar", "--sha", sha)
	if r.code != 1 || !strings.Contains(r.errOut, "main has a merge in progress") {
		t.Fatalf("mid-merge: %+v", r)
	}
	if got := bareState(t, other); got != before {
		t.Fatalf("a refusal changed the repository:\n%s", got)
	}
}

func TestAuditF5NoWorktreeHasTheDefaultBranch(t *testing.T) {
	bothSettings(t, auditNoWorktreeHasTheDefaultBranch)
}

func auditNoWorktreeHasTheDefaultBranch(t *testing.T, setting func()) {
	t.Helper()
	bare, main, other := bareLayout(t)
	wt, sha := bareTask(t, bare, main)
	setting()
	gitc(t, main, "switch", "-q", "-c", "elsewhere")
	writeTask(t, other, "09-baz.md")
	before := bareState(t, other)

	for _, args := range [][]string{
		{"task", "start", "09-baz"},
		{"task", "finish", "08-bar", "--sha", sha},
	} {
		r := rig(t, other, nil, nil, args...)
		if r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "no worktree has main checked out") {
			t.Fatalf("%v: %+v", args, r)
		}
	}
	if got := bareState(t, other); got != before || !exists(wt) || exists(filepath.Join(bare, ".worktrees")) {
		t.Fatalf("a refusal changed the repository:\n%s", got)
	}
}

func TestAuditF5FinishNeverTakesTheMainWorktree(t *testing.T) {
	bothSettings(t, auditFinishNeverTakesTheMainWorktree)
}

func auditFinishNeverTakesTheMainWorktree(t *testing.T, setting func()) {
	t.Helper()
	_, main, other := bareLayout(t)
	setting()
	sha := gitc(t, main, "rev-parse", "HEAD")
	before := bareState(t, other)

	r := rig(t, other, nil, nil, "task", "finish", "main", "--sha", sha)
	if r.code != 1 || !strings.Contains(r.errOut, "no worktree for task main") {
		t.Fatalf("finish: %+v", r)
	}
	if got := bareState(t, other); got != before || !exists(main) {
		t.Fatalf("a refusal changed the repository:\n%s", got)
	}
}

func TestAuditF5WorkspaceAroundABareDirectory(t *testing.T) {
	bothSettings(t, auditWorkspaceAroundABareDirectory)
}

// The worktrees may sit inside the bare directory: the workspace that encloses
// the repository is still the one the task files come from.
func auditWorkspaceAroundABareDirectory(t *testing.T, setting func()) {
	t.Helper()
	isolate(t)
	src, _ := newRepo(t)
	ws := filepath.Join(filepath.Dir(src), "ws")
	bare := filepath.Join(ws, "code.git")
	main, other := filepath.Join(bare, "main"), filepath.Join(bare, "other")
	gitc(t, filepath.Dir(src), "init", "-q", "-b", "main", ws)
	gitc(t, ws, "clone", "-q", "--bare", src, bare)
	gitc(t, bare, "worktree", "add", "-q", main, "main")
	gitc(t, bare, "worktree", "add", "-q", "-b", "other", other)
	writeTask(t, ws, "08-bar.md")

	spec := "docs/plan/tasks/08-bar.md"
	if p, ok := (&app{}).specFile(ctx, git.Repo{Dir: main}, bare, spec); !ok || p != taskPath(ws, "08-bar") {
		t.Fatalf("specFile = %q, %v", p, ok)
	}
	setting()
	r := rig(t, other, nil, nil, "task", "start", "08-bar")
	if r.code != 0 || !strings.Contains(r.out, "enforced from "+filepath.ToSlash(taskPath(ws, "08-bar"))+"\n") {
		t.Fatalf("start: %+v", r)
	}
	if r := rig(t, other, nil, nil, "push", "08-bar"); r.code != 0 {
		t.Fatalf("push: %+v", r)
	}
}

// explicitBare makes git refuse to work from inside a bare directory, through a
// global config file that only this test reads.
func explicitBare(t *testing.T) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	mustWrite(t, cfg, "[safe]\n\tbareRepository = explicit\n")
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
}

// bothSettings runs test without and with safe.bareRepository=explicit; test
// calls setting once its fixture is built.
func bothSettings(t *testing.T, test func(t *testing.T, setting func())) {
	t.Helper()
	t.Run("default", func(t *testing.T) {
		t.Helper()
		test(t, func() {})
	})
	t.Run("explicit", func(t *testing.T) {
		t.Helper()
		test(t, func() { explicitBare(t) })
	})
}

// start, push and finish work whatever the bare directory and the default
// branch are called; "dev" is named by the bare HEAD only.
func TestAuditF5EveryBareLayout(t *testing.T) {
	for _, dir := range []string{"bare.git", "proj/.git"} {
		for _, def := range []string{"main", "dev"} {
			t.Run(dir+" "+def, func(t *testing.T) {
				bothSettings(t, func(t *testing.T, setting func()) {
					t.Helper()
					bare, main, other := bareLayoutAt(t, filepath.FromSlash(dir))
					if def != "main" {
						gitc(t, main, "branch", "-m", "main", def)
						gitc(t, bare, "symbolic-ref", "HEAD", "refs/heads/"+def)
					}
					setting()

					r := rig(t, other, nil, nil, "task", "start", "08-bar")
					wt := filepath.Join(main, ".worktrees", "main", "08-bar")
					if r.code != 0 || !strings.Contains(r.out, "WORKTREE: "+wt+"\n") {
						t.Fatalf("start: %+v\nwant worktree %s", r, wt)
					}
					sha := commitIn(t, wt, "new.txt", "x\n")
					// "08" needs the task-file lookup, "08-bar" the worktree's own.
					if r := rig(t, other, nil, nil, "push", "08"); r.code != 0 {
						t.Fatalf("push: %+v", r)
					}
					r = rig(t, wt, nil, nil, "task", "finish", "08-bar", "--sha", sha)
					if r.code != 0 || !strings.Contains(r.out, " -> "+def+"\n") {
						t.Fatalf("finish: %+v", r)
					}
					if got := gitc(t, main, "rev-parse", "HEAD^2"); got != sha || exists(wt) {
						t.Fatalf("HEAD^2 = %s, want %s; worktree left: %v", got, sha, exists(wt))
					}
				})
			})
		}
	}
}

// A listed worktree whose folder now holds another repository does not say what
// the default branch is.
func TestAuditF5AnotherRepositoryAtAWorktreePath(t *testing.T) {
	bare, _, other := bareLayout(t)
	stale := filepath.Join(filepath.Dir(other), "aaa") // git lists it before main
	gitc(t, bare, "worktree", "add", "-q", "-b", "aaa", stale)
	if err := os.RemoveAll(stale); err != nil {
		t.Fatal(err)
	}
	gitc(t, filepath.Dir(stale), "init", "-q", "-b", "master", stale)
	commitIn(t, stale, "theirs.txt", "x\n")

	if r := rig(t, other, nil, nil, "task", "start", "08-bar"); r.code != 0 {
		t.Fatalf("start: %+v", r)
	}
}

// A clone made where the main worktree was is still listed there, on main, but
// is not a worktree of this repository.
func TestAuditF5ACloneWhereTheMainWorktreeWas(t *testing.T) {
	bothSettings(t, auditACloneWhereTheMainWorktreeWas)
}

func auditACloneWhereTheMainWorktreeWas(t *testing.T, setting func()) {
	t.Helper()
	bare, main, other := bareLayout(t)
	wt := filepath.Join(filepath.Dir(other), "08-bar")
	gitc(t, bare, "worktree", "add", "-q", "-b", "task/08-bar", wt, "main")
	sha := commitIn(t, wt, "new.txt", "x\n")
	if err := os.RemoveAll(main); err != nil {
		t.Fatal(err)
	}
	gitc(t, filepath.Dir(main), "clone", "-q", bare, main)
	writeTask(t, main, "09-baz.md")
	setting()
	before, clone := bareState(t, other), bareState(t, main)

	for _, args := range [][]string{
		{"task", "start", "09-baz"},
		{"task", "finish", "08-bar", "--sha", sha},
	} {
		r := rig(t, other, nil, nil, args...)
		if r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "no worktree has main checked out") {
			t.Fatalf("%v: %+v", args, r)
		}
	}
	if got := bareState(t, other); got != before || !exists(wt) {
		t.Fatalf("a refusal changed the bare repository:\n%s", got)
	}
	if got := bareState(t, main); got != clone || exists(filepath.Join(main, ".worktrees")) {
		t.Fatalf("a refusal changed the clone:\n%s", got)
	}
}

// The folder where the main worktree was is still listed there, on main, but git
// run in it answers for something else.
func TestAuditF5AStaleRecordOfTheMainWorktree(t *testing.T) {
	empty := func(t *testing.T, _, main string) {
		t.Helper()
		if err := os.Mkdir(main, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, bare, main string // below the workspace
		replace          func(t *testing.T, bare, main string)
	}{
		{"empty folder in the bare directory", "code.git", "code.git/main", empty},
		{"empty folder beside a bare .git", "proj/.git", "proj/main", empty},
		{"empty folder in another worktree", "code.git", "code.git/other/main", empty},
		{"a worktree on another branch moved there", "code.git", "code.git/main", func(t *testing.T, bare, main string) {
			t.Helper()
			x := filepath.Join(filepath.Dir(bare), "x")
			gitc(t, bare, "worktree", "add", "-q", "-b", "xbranch", x)
			if err := os.Rename(x, main); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			bothSettings(t, func(t *testing.T, setting func()) {
				t.Helper()
				isolate(t)
				src, _ := newRepo(t)
				ws := filepath.Join(filepath.Dir(src), "ws")
				bare := filepath.Join(ws, filepath.FromSlash(c.bare))
				main := filepath.Join(ws, filepath.FromSlash(c.main))
				other := filepath.Join(filepath.Dir(bare), "other")
				if c.bare == "code.git" {
					other = filepath.Join(bare, "other")
				}
				gitc(t, filepath.Dir(src), "init", "-q", "-b", "main", ws)
				gitc(t, ws, "clone", "-q", "--bare", src, bare)
				gitc(t, bare, "worktree", "add", "-q", "-b", "other", other, "main")
				gitc(t, bare, "worktree", "add", "-q", main, "main")
				wt := filepath.Join(ws, "08-bar")
				gitc(t, bare, "worktree", "add", "-q", "-b", "task/08-bar", wt, "main")
				sha := commitIn(t, wt, "new.txt", "x\n")
				writeTask(t, ws, "09-baz.md")
				if err := os.RemoveAll(main); err != nil {
					t.Fatal(err)
				}
				c.replace(t, bare, main)
				setting()
				before := bareState(t, other)
				left, err := os.ReadDir(main)
				if err != nil {
					t.Fatal(err)
				}

				for _, args := range [][]string{
					{"task", "start", "09-baz"},
					{"task", "finish", "08-bar", "--sha", sha},
				} {
					r := rig(t, other, nil, nil, args...)
					if r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "no worktree has main checked out") {
						t.Fatalf("%v: %+v", args, r)
					}
				}
				now, err := os.ReadDir(main)
				if err != nil {
					t.Fatal(err)
				}
				if got := bareState(t, other); got != before || !exists(wt) || len(now) != len(left) {
					t.Fatalf("a refusal changed something: %v\n%s", now, got)
				}
			})
		})
	}
}

// gitRuns runs rig and returns the git commands rig itself started, each as its
// first two arguments after -C <dir>.
func gitRuns(t *testing.T, cwd string, env map[string]string, args ...string) []string {
	t.Helper()
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	r := rig(t, cwd, nil, env, args...)
	t.Setenv("GIT_TRACE2_EVENT", "0")
	if r.code != 0 {
		t.Fatalf("%v: %+v", args, r)
	}
	b, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	var runs []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var e struct {
			Event, Sid string
			Argv       []string
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		// A sid with a "/" is a git that git started.
		if e.Event != "start" || strings.Contains(e.Sid, "/") {
			continue
		}
		argv := e.Argv[1:]
		if len(argv) > 2 && argv[0] == "-C" {
			argv = argv[2:]
		}
		runs = append(runs, strings.Join(argv[:min(2, len(argv))], " "))
	}
	return runs
}

// AC6: the expected commands are what main runs in a layout that is not bare.
func TestNotBareRunsTheSameGitCommands(t *testing.T) {
	isolate(t)
	repo, _ := newRepo(t)
	env := startWorkflowEnv(t)
	writeTask(t, repo, "the-spec.md")
	newStoreTask(t, repo, env, "has-spec", "spec=docs/plan/tasks/the-spec.md")
	check := func(want []string, args ...string) {
		t.Helper()
		if got := gitRuns(t, repo, env, args...); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%v ran %d git commands, want %d:\n%q", args, len(got), len(want), got)
		}
	}

	check([]string{
		"worktree list", "rev-parse --path-format=absolute", "config user.name",
		"for-each-ref --format=%(objectname) %(refname)", "cat-file --batch",
		"worktree list", "worktree list", "worktree list", "remote get-url",
		"show-ref --verify", "symbolic-ref --quiet", "show-ref --verify", "fetch --quiet",
		"rev-parse -q", "rev-parse -q", "show-ref --verify", "worktree add",
		"rev-parse --absolute-git-dir",
	}, "task", "start", "has-spec")
	wt := filepath.Join(repo, ".worktrees", "repo", "has-spec")
	sha := commitIn(t, wt, "new.txt", "x\n")
	check([]string{
		"rev-parse --show-toplevel", "worktree list", "remote get-url",
		"rev-parse --path-format=absolute", "config user.name",
		"for-each-ref --format=%(objectname) %(refname)", "cat-file --batch",
		"worktree list", "worktree list", "symbolic-ref --quiet", "show-ref --verify",
		"show-ref --verify", "remote get-url", "push --no-follow-tags",
	}, "push", "has-spec")
	check([]string{
		"worktree list", "worktree list", "status --porcelain", "rev-parse -q", "rev-parse -q",
		"symbolic-ref --quiet", "show-ref --verify", "rev-parse --git-path",
		"rev-parse --git-path", "rev-parse --git-path", "rev-parse --git-path",
		"rev-parse --git-path", "rev-parse --git-path", "rev-parse --git-path",
		"status --porcelain", "switch --quiet", "merge --no-ff", "rev-parse -q",
		"worktree remove", "worktree list", "merge-base --is-ancestor", "update-ref -d",
		"config --remove-section",
	}, "task", "finish", "has-spec", "--sha", sha)
}

// besideLayout is a workspace repository ws with a bare ws/proj/.git and the
// worktrees ws/proj/main, on the default branch, and ws/proj/other. git lists
// proj for the bare repository. No task file is written.
func besideLayout(t *testing.T) (ws, proj, main, other string) {
	t.Helper()
	isolate(t)
	src, _ := newRepo(t)
	ws = filepath.Join(filepath.Dir(src), "ws")
	proj = filepath.Join(ws, "proj")
	bare := filepath.Join(proj, ".git")
	main, other = filepath.Join(proj, "main"), filepath.Join(proj, "other")
	gitc(t, filepath.Dir(src), "init", "-q", "-b", "main", ws)
	gitc(t, ws, "clone", "-q", "--bare", src, bare)
	gitc(t, bare, "worktree", "add", "-q", main, "main")
	gitc(t, bare, "worktree", "add", "-q", "-b", "other", other, "main")
	return ws, proj, main, other
}

func TestAuditF5BesideStart(t *testing.T) {
	bothSettings(t, func(t *testing.T, setting func()) {
		t.Helper()
		_, proj, main, other := besideLayout(t)
		writeTask(t, proj, "08-bar.md")
		setting()

		r := rig(t, other, nil, nil, "task", "start", "08-bar")
		wt := filepath.Join(main, ".worktrees", "main", "08-bar")
		tf := filepath.ToSlash(taskPath(proj, "08-bar"))
		if r.code != 0 || !strings.Contains(r.out, "WORKTREE: "+wt+"\n") || !strings.Contains(r.out, "enforced from "+tf+"\n") {
			t.Fatalf("start: %+v\nwant worktree %s from %s", r, wt, tf)
		}
	})
}

// push finds the file with a main worktree and without one.
func TestAuditF5BesidePush(t *testing.T) {
	for _, detached := range []bool{false, true} {
		t.Run(fmt.Sprintf("main worktree detached %v", detached), func(t *testing.T) {
			bothSettings(t, func(t *testing.T, setting func()) {
				t.Helper()
				_, proj, main, other := besideLayout(t)
				gitc(t, other, "branch", "task/08-bar")
				writeTask(t, proj, "08-bar.md")
				if detached {
					gitc(t, main, "switch", "-q", "--detach")
				}
				setting()

				r := rig(t, other, nil, nil, "push", "08-bar")
				if r.code != 0 || r.out != "pushed task/08-bar to origin\n" {
					t.Fatalf("push: %+v", r)
				}
			})
		})
	}
}

func TestAuditF5BesideSpecField(t *testing.T) {
	bothSettings(t, func(t *testing.T, setting func()) {
		t.Helper()
		_, proj, main, other := besideLayout(t)
		env := startWorkflowEnv(t)
		writeTask(t, proj, "the-spec.md")
		newStoreTask(t, other, env, "has-spec", "spec=docs/plan/tasks/the-spec.md")
		setting()

		r := rig(t, other, nil, env, "task", "start", "has-spec")
		if r.code != 0 {
			t.Fatalf("start: %+v", r)
		}
		wt := filepath.Join(main, ".worktrees", "main", "has-spec")
		if got, want := markerOf(t, wt), filepath.ToSlash(taskPath(proj, "the-spec")); got != want {
			t.Fatalf("marker = %s, want %s", got, want)
		}
	})
}

// AC10: the main worktree, then the folder git lists, then the repository
// around it. Only a file in the last one is a workspace's.
func TestAuditF5BesideOrder(t *testing.T) {
	ws, proj, main, other := besideLayout(t)
	name := func(n string) bool { return n == "08-bar.md" }
	check := func(root string) {
		t.Helper()
		p, inWorkspace, ok, err := findTaskFile(ctx, git.Repo{Dir: other}, name)
		if err != nil || !ok || p != taskPath(root, "08-bar") || inWorkspace != (root == ws) {
			t.Errorf("findTaskFile = %q, %v, %v, %v; want it in %s", p, inWorkspace, ok, err, root)
		}
	}
	places := []string{main, proj, ws}
	for _, root := range places {
		writeTask(t, root, "08-bar.md")
	}
	for _, root := range places {
		check(root)
		p, ok := (&app{}).specFile(ctx, git.Repo{Dir: main}, proj, "docs/plan/tasks/08-bar.md")
		if !ok || p != taskPath(root, "08-bar") {
			t.Errorf("specFile = %q, %v; want it in %s", p, ok, root)
		}
		if err := os.Remove(taskPath(root, "08-bar")); err != nil {
			t.Fatal(err)
		}
	}

	// With no main worktree the search starts at the folder git lists.
	gitc(t, main, "switch", "-q", "--detach")
	for _, root := range places {
		writeTask(t, root, "08-bar.md")
	}
	for _, root := range places[1:] {
		check(root)
		if err := os.Remove(taskPath(root, "08-bar")); err != nil {
			t.Fatal(err)
		}
	}
}
