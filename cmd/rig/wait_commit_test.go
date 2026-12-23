//go:build !windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The stubs log every call. Look n is answered by runs.n, else by runs.
const ghStub = `#!/bin/sh
echo "$*" >> "$STUB/calls"
case "$*" in
"repo view "*|"api --hostname "*) # as gh does, colour the JSON when told to
  [ -n "$GH_FORCE_TTY$CLICOLOR_FORCE" ] && { printf '\033[1;37m{\033[m\n'; exit 0; } ;;
esac
case "$*" in
"repo view "*)
  [ -f "$STUB/norepo" ] && { echo 'no git remotes found' >&2; exit 1; }
  if [ -f "$STUB/repo" ]; then cat "$STUB/repo"; else echo '{"url":"https://github.com/o/r"}'; fi ;;
"api --hostname "*" repos/"*"/actions/runs?head_sha="*)
  echo x >> "$STUB/looks"
  n=$(wc -l < "$STUB/looks" | tr -d ' ')
  [ -f "$STUB/broken" ] && { echo 'gh: Server Error (HTTP 502)' >&2; exit 1; }
  if [ -f "$STUB/runs.$n" ]; then cat "$STUB/runs.$n"; else cat "$STUB/runs"; fi ;;
"api --hostname "*" repos/"*"/actions/workflows?per_page=100&page="*)
  cat "$STUB/workflows.${4##*page=}" ;;
"run watch "*) [ -f "$STUB/red" ] && exit 1; exit 0 ;;
"run view "*" --json conclusion "*) echo failure ;;
"run view "*" --json jobs "*) echo build ;;
"run view "*" --log-failed") printf 'build\tstep\t##[error]boom\n' ;;
*) echo "stub: unexpected: $*" >&2; exit 99 ;;
esac
`

const glabStub = `#!/bin/sh
echo "$*" >> "$STUB/calls"
case "$*" in
"api projects/:id/pipelines?sha="*) cat "$STUB/runs" ;;
"api projects/:id/pipelines/"*) echo '{"id":7,"status":"success"}' ;;
*) echo "stub: unexpected: $*" >&2; exit 99 ;;
esac
`

type commitEnv struct {
	t         *testing.T
	repo, sha string
	stub      string
}

// newCommitEnv is a repository whose origin selects a real adapter, with
// stub gh and glab first on PATH.
func newCommitEnv(t *testing.T, host string) *commitEnv {
	t.Helper()
	repo, _ := newRepo(t)
	gitc(t, repo, "remote", "set-url", "origin", "git@"+host+":o/r.git")
	bin := t.TempDir()
	for name, script := range map[string]string{"gh": ghStub, "glab": glabStub} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e := &commitEnv{t: t, repo: repo, sha: gitc(t, repo, "rev-parse", "HEAD"), stub: t.TempDir()}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("STUB", e.stub)
	// The caller's must not reach the adapter or the stubs.
	for _, k := range []string{"GH_REPO", "GH_FORCE_TTY", "CLICOLOR_FORCE"} {
		t.Setenv(k, "")
	}
	return e
}

func (e *commitEnv) put(name, body string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.stub, name), []byte(body), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// runs sets what a look returns, as GitHub lists them.
func (e *commitEnv) runs(name string, runs ...string) {
	e.put(name, `{"workflow_runs":[`+strings.Join(runs, ",")+`]}`)
}

func ghRun(id int, path, event, branch string, workflow int) string {
	return `{"id":` + strconv.Itoa(id) + `,"name":"a run-name","path":"` + path + `","event":"` + event +
		`","head_branch":"` + branch + `","workflow_id":` + strconv.Itoa(workflow) + `}`
}

func (e *commitEnv) calls() string {
	b, _ := os.ReadFile(filepath.Join(e.stub, "calls"))
	return string(b)
}

func (e *commitEnv) looks() int {
	b, _ := os.ReadFile(filepath.Join(e.stub, "looks"))
	return strings.Count(string(b), "\n")
}

// reset forgets the calls made so far.
func (e *commitEnv) reset() {
	_ = os.Remove(filepath.Join(e.stub, "calls"))
	_ = os.Remove(filepath.Join(e.stub, "looks"))
}

func (e *commitEnv) wait(grace time.Duration, env map[string]string, args ...string) result {
	e.t.Helper()
	var out, errOut bytes.Buffer
	empty := e.t.TempDir()
	a := &app{
		stdout: &out, stderr: &errOut, cwd: e.repo,
		getenv:    func(k string) string { return env[k] },
		forge:     selectForgeWith(func() (string, error) { return empty, nil }),
		waitGrace: grace, waitPause: time.Millisecond,
	}
	code := a.run(ctx, append([]string{"pr", "wait"}, args...))
	return result{code, out.String(), errOut.String()}
}

func TestWaitCommitRunAppears(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	e.runs("runs.1")
	e.runs("runs", ghRun(41, ".github/workflows/release.yml", "push", "v1", 1))
	r := e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "release.yml")
	if r != (result{0, "CI green: run 41\n", ""}) || e.looks() != 2 {
		t.Fatalf("green: %+v, %d looks", r, e.looks())
	}

	e.reset()
	e.put("red", "")
	r = e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "release.yml")
	want := e.wait(time.Minute, nil, "--run", "41")
	if r != want || r.code != 1 || !strings.HasPrefix(r.out, "CI red: run 41 (failure)\nFailed jobs:\n  build\n--- log tail ---\n") {
		t.Fatalf("red: %+v\nwant %+v", r, want)
	}
}

func TestWaitCommitNoRunAppears(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	short := e.sha[:7]
	e.runs("runs",
		ghRun(3, ".github/workflows/site-dispatch.yml", "release", "v1", 3),
		ghRun(2, ".github/workflows/release.yml", "push", "v1", 2),
		ghRun(1, ".github/workflows/ci.yml@refs/heads/main", "push", "main", 1),
		ghRun(0, ".github/workflows/ci.yml", "push", "main", 1))
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--workflow", "relase.yml"},
			"no run of relase.yml appeared on " + short + " after waiting 30ms (runs there: ci.yml, release.yml, site-dispatch.yml)"},
		{[]string{"--workflow", "release.yml", "--event", "push", "--branch", "v2"},
			"no run of release.yml (event push, branch v2) appeared on " + short +
				" after waiting 30ms (runs there: ci.yml push main, release.yml push v1, site-dispatch.yml release v1)"},
	} {
		r := e.wait(30*time.Millisecond, nil, append([]string{"--commit", e.sha}, tc.args...)...)
		if r != (result{2, "", "ci-wait: " + tc.want + "\n"}) {
			t.Errorf("%v: %+v", tc.args, r)
		}
	}

	e.runs("runs")
	r := e.wait(30*time.Millisecond, nil, "--commit", e.sha, "--workflow", "release.yml")
	if r != (result{2, "", "ci-wait: no run of release.yml appeared on " + short + " after waiting 30ms\n"}) {
		t.Errorf("no runs: %+v", r)
	}
}

func TestWaitCommitTakesNewestMatch(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	const rel = ".github/workflows/release.yml"
	e.runs("runs",
		ghRun(9, ".github/workflows/ci.yml", "push", "v1", 1),
		ghRun(8, rel, "release", "v1", 2),
		ghRun(7, rel, "push", "main", 2),
		ghRun(6, rel, "push", "v1", 2),
		ghRun(5, rel, "push", "v1", 2))
	r := e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "release.yml", "--event", "push", "--branch", "v1")
	if r != (result{0, "CI green: run 6\n", ""}) || e.looks() != 1 {
		t.Fatalf("%+v, %d looks", r, e.looks())
	}
}

func TestWaitCommitSendsFullID(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	e.runs("runs", ghRun(4, ".github/workflows/ci.yml", "push", "main", 1))
	gitc(t, e.repo, "tag", "-a", "v1", "-m", "v1")
	sent := func(sha string) string {
		return "repo view --json url\napi --hostname github.com repos/o/r/actions/runs?head_sha=" + sha + "&per_page=100\n"
	}
	unknown := strings.Repeat("AB12", 10)
	for rev, sha := range map[string]string{
		"v1": e.sha, "main": e.sha, "HEAD": e.sha, e.sha[:8]: e.sha,
		unknown: strings.ToLower(unknown),
	} {
		e.reset()
		r := e.wait(time.Minute, nil, "--commit", rev, "--workflow", "ci.yml")
		if r.code != 0 || !strings.HasPrefix(e.calls(), sent(sha)) {
			t.Errorf("--commit %s: %+v, calls %q", rev, r, e.calls())
		}
	}

	e.reset()
	r := e.wait(time.Minute, nil, "--commit", "v9", "--workflow", "ci.yml")
	if r.code != 2 || r.out != "" || r.errOut != "ci-wait: no such commit: v9\n" || e.calls() != "" {
		t.Errorf("unknown name: %+v, calls %q", r, e.calls())
	}
}

func TestWaitCommitEndsEarly(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	e.runs("runs")
	start := time.Now()
	r := e.wait(time.Minute, map[string]string{"CI_WAIT_TIMEOUT": "1"}, "--commit", e.sha, "--workflow", "ci.yml")
	want := "ci-wait: timed out after 1s waiting on ci.yml on " + e.sha[:7] + "\n"
	if r != (result{2, "", want}) || time.Since(start) > 5*time.Second {
		t.Fatalf("timeout: %+v after %s", r, time.Since(start))
	}

	e.reset()
	e.put("broken", "")
	r = e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "ci.yml")
	if r != (result{2, "", "ci-wait: gh failed: gh: Server Error (HTTP 502)\n"}) || e.looks() != 1 {
		t.Fatalf("forge error: %+v, %d looks", r, e.looks())
	}
}

func TestWaitCommitUsage(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	usage := "ci-wait: usage: rig pr wait <pr-number | --run <run-id> | --commit <rev> " +
		"[--workflow <file or name>] [--event <event>] [--branch <name>]> [--repo <dir>]\n"
	for _, args := range [][]string{
		{"--commit", "HEAD", "12"},
		{"--commit", "HEAD", "--run", "3"},
		{"--workflow", "ci.yml", "12"},
		{"--event", "push", "--run", "3"},
		{"--branch", "main", "12"},
	} {
		if r := e.wait(time.Minute, nil, args...); r != (result{2, "", usage}) {
			t.Errorf("%v: %+v", args, r)
		}
	}
	r := e.wait(time.Minute, nil, "--commit", "HEAD")
	if r != (result{2, "", "ci-wait: GitHub needs --workflow <file or name> with --commit\n"}) {
		t.Errorf("GitHub without --workflow: %+v", r)
	}
	gitc(t, e.repo, "remote", "set-url", "origin", "git@gitlab.com:o/r.git")
	r = e.wait(time.Minute, nil, "--commit", "HEAD", "--workflow", "ci.yml")
	if r != (result{2, "", "ci-wait: GitLab has no workflows: leave --workflow out\n"}) {
		t.Errorf("GitLab with --workflow: %+v", r)
	}
	if e.calls() != "" {
		t.Errorf("forge requests: %q", e.calls())
	}
}

func TestWaitCommitWorkflowName(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	e.runs("runs",
		ghRun(12, "dynamic/pages/pages-build-deployment", "dynamic", "main", 99),
		ghRun(11, ".github/workflows/release.yml", "push", "v1", 2))
	// The workflow asked for is on the second page.
	page := make([]string, 100)
	for i := range page {
		page[i] = `{"id":` + strconv.Itoa(1000+i) + `,"name":"other"}`
	}
	e.put("workflows.1", `{"workflows":[`+strings.Join(page, ",")+`]}`)
	e.put("workflows.2", `{"workflows":[{"id":2,"name":"Release it"}]}`)
	for _, workflow := range []string{"release.yml", "Release it"} {
		r := e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", workflow)
		if r != (result{0, "CI green: run 11\n", ""}) {
			t.Errorf("--workflow %q: %+v", workflow, r)
		}
	}
	// The run's own name is never used.
	r := e.wait(30*time.Millisecond, nil, "--commit", e.sha, "--workflow", "a run-name")
	if r.code != 2 || !strings.HasPrefix(r.errOut, "ci-wait: no run of a run-name appeared on ") {
		t.Errorf("run-name: %+v", r)
	}
}

func TestWaitCommitForcedColour(t *testing.T) {
	for name, value := range map[string]string{"GH_FORCE_TTY": "120", "CLICOLOR_FORCE": "1"} {
		t.Run(name, func(t *testing.T) {
			e := newCommitEnv(t, "github.com")
			t.Setenv(name, value)
			e.runs("runs", ghRun(5, ".github/workflows/release.yml", "push", "v1", 2))
			e.put("workflows.1", `{"workflows":[{"id":2,"name":"Release it"}]}`)
			r := e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "Release it")
			if r != (result{0, "CI green: run 5\n", ""}) {
				t.Errorf("%+v, calls %q", r, e.calls())
			}
		})
	}
}

func TestWaitCommitUsesRepositoryHost(t *testing.T) {
	// The second origin's host is an SSH alias: only gh knows the real one.
	for _, origin := range []string{"ghe.example.com", "github-work"} {
		e := newCommitEnv(t, origin)
		e.put("repo", `{"url":"https://ghe.example.com/team/app"}`)
		e.runs("runs", ghRun(5, ".github/workflows/release.yml", "push", "v1", 2))
		e.put("workflows.1", `{"workflows":[{"id":2,"name":"Release it"}]}`)
		r := e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "Release it")
		want := "repo view --json url\n" +
			"api --hostname ghe.example.com repos/team/app/actions/runs?head_sha=" + e.sha + "&per_page=100\n" +
			"api --hostname ghe.example.com repos/team/app/actions/workflows?per_page=100&page=1\n"
		if r != (result{0, "CI green: run 5\n", ""}) || !strings.HasPrefix(e.calls(), want) {
			t.Errorf("origin %s: %+v, calls %q", origin, r, e.calls())
		}
	}
}

func TestWaitCommitPassesGHRepo(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	t.Setenv("GH_REPO", "ghe.example.com/team/app")
	e.put("repo", `{"url":"https://ghe.example.com/team/app"}`)
	e.runs("runs", ghRun(5, ".github/workflows/ci.yml", "push", "main", 1))
	r := e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "ci.yml")
	want := "repo view ghe.example.com/team/app --json url\napi --hostname ghe.example.com repos/team/app/"
	if r != (result{0, "CI green: run 5\n", ""}) || !strings.HasPrefix(e.calls(), want) {
		t.Fatalf("%+v, calls %q", r, e.calls())
	}
}

func TestWaitCommitResolvesRepositoryOnce(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	e.runs("runs.1")
	e.runs("runs.2")
	e.runs("runs", ghRun(5, ".github/workflows/ci.yml", "push", "main", 1))
	r := e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "ci.yml")
	if r.code != 0 || e.looks() != 3 || strings.Count(e.calls(), "repo view ") != 1 {
		t.Fatalf("%+v, %d looks, calls %q", r, e.looks(), e.calls())
	}
}

func TestWaitCommitRepositoryUnresolved(t *testing.T) {
	e := newCommitEnv(t, "github.com")
	for _, tc := range []struct{ file, body, want string }{
		{"norepo", "", "ci-wait: gh failed: no git remotes found\n"},
		{"repo", `{"url":""}`, "ci-wait: gh repo view: unreadable repository URL \"\"\n"},
	} {
		e.reset()
		_ = os.Remove(filepath.Join(e.stub, "norepo"))
		e.put(tc.file, tc.body)
		r := e.wait(time.Minute, nil, "--commit", e.sha, "--workflow", "ci.yml")
		if r != (result{2, "", tc.want}) || e.calls() != "repo view --json url\n" {
			t.Errorf("%s: %+v, calls %q", tc.file, r, e.calls())
		}
	}
}

func TestWaitCommitGitLabPipeline(t *testing.T) {
	e := newCommitEnv(t, "gitlab.com")
	e.put("runs", `[{"id":9,"ref":"main","source":"schedule"},{"id":8,"ref":"v1","source":"push"},{"id":7,"ref":"main","source":"push"}]`)
	r := e.wait(time.Minute, nil, "--commit", "HEAD", "--event", "push", "--branch", "main")
	if r != (result{0, "CI green: run 7\n", ""}) ||
		!strings.HasPrefix(e.calls(), "api projects/:id/pipelines?sha="+e.sha+"&per_page=100\n") {
		t.Fatalf("%+v, calls %q", r, e.calls())
	}

	r = e.wait(30*time.Millisecond, nil, "--commit", "HEAD", "--branch", "v2")
	want := "ci-wait: no pipeline (branch v2) appeared on " + e.sha[:7] +
		" after waiting 30ms (runs there: pipeline push main, pipeline push v1, pipeline schedule main)\n"
	if r != (result{2, "", want}) {
		t.Errorf("no match: %+v", r)
	}

	e.put("runs", `[]`)
	r = e.wait(30*time.Millisecond, nil, "--commit", "HEAD")
	if r != (result{2, "", "ci-wait: no pipeline appeared on " + e.sha[:7] + " after waiting 30ms\n"}) {
		t.Errorf("none: %+v", r)
	}
	r = e.wait(time.Minute, map[string]string{"CI_WAIT_TIMEOUT": "1"}, "--commit", "HEAD")
	if r != (result{2, "", "ci-wait: timed out after 1s waiting on pipeline on " + e.sha[:7] + "\n"}) {
		t.Errorf("timeout: %+v", r)
	}
}
