package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/forge/forgetest"
)

func TestWaitGreen(t *testing.T) {
	f := &forgetest.Forge{Wait: forge.WaitResult{Green: true}}
	if r := rig(t, t.TempDir(), f, nil, "pr", "wait", "12"); r.code != 0 || r.out != "CI green: PR #12\n" {
		t.Fatalf("%+v", r)
	}
	if r := rig(t, t.TempDir(), f, nil, "pr", "wait", "--run", "345"); r.code != 0 || r.out != "CI green: run 345\n" {
		t.Fatalf("%+v", r)
	}
	if f.Calls[0] != "WaitChecks {PR:12 Run:0}" || f.Calls[1] != "WaitChecks {PR:0 Run:345}" {
		t.Fatalf("calls = %q", f.Calls)
	}
}

func TestWaitRedPR(t *testing.T) {
	f := &forgetest.Forge{
		Wait: forge.WaitResult{Failed: []forge.Check{{Name: "build"}, {Name: "lint"}}},
		Logs: []forge.LogLine{
			{Job: "build", Text: "build\t-\t\x1b[36;1mstep\x1b[0m\r"},
			{Job: "build", Text: "build\t-\t##[error]boom\r"},
			{Job: "build", Text: "build\t-\tCleaning up\r"},
		},
	}
	r := rig(t, t.TempDir(), f, nil, "pr", "wait", "12")
	want := "CI red: PR #12\nFailed checks:\n  build\n  lint\n--- log tail ---\nbuild\t-\tstep\nbuild\t-\t##[error]boom\n"
	if r.code != 1 || r.out != want {
		t.Fatalf("got %q\nwant %q", r.out, want)
	}

	f.LogsErr = forge.ErrNoLogs
	r = rig(t, t.TempDir(), f, nil, "pr", "wait", "12")
	if r.code != 1 || r.out != "CI red: PR #12\nFailed checks:\n  build\n  lint\n" {
		t.Fatalf("no logs: %q", r.out)
	}
}

func TestWaitRedRun(t *testing.T) {
	f := &forgetest.Forge{Wait: forge.WaitResult{Conclusion: "failure", Failed: []forge.Check{{Name: "test (ubuntu)"}}}}
	r := rig(t, t.TempDir(), f, nil, "pr", "wait", "--run", "345")
	want := "CI red: run 345 (failure)\nFailed jobs:\n  test (ubuntu)\n--- log tail ---\n(no failed-job log available from gh yet)\n"
	if r.code != 1 || r.out != want {
		t.Fatalf("got %q\nwant %q", r.out, want)
	}
}

func TestWaitErrorsExit2(t *testing.T) {
	f := &forgetest.Forge{WaitErr: errors.New("gh failed: no checks reported on the 'x' branch")}
	r := rig(t, t.TempDir(), f, nil, "pr", "wait", "12")
	if r.code != 2 || r.errOut != "ci-wait: gh failed: no checks reported on the 'x' branch\n" || r.out != "" {
		t.Fatalf("%+v", r)
	}

	if len(f.Calls) != 1 {
		t.Fatalf("not ErrNoChecks, so no retry: %q", f.Calls)
	}

	f = &forgetest.Forge{WaitBlock: true}
	start := time.Now()
	r = rig(t, t.TempDir(), f, map[string]string{"CI_WAIT_TIMEOUT": "1"}, "pr", "wait", "12")
	if r.code != 2 || r.errOut != "ci-wait: timed out after 1s waiting on PR #12\n" {
		t.Fatalf("timeout: %+v", r)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the timeout did not stop the wait")
	}
}

// waitWith runs `pr wait` with the no-checks grace and pause shortened.
func waitWith(t *testing.T, f forge.Forge, grace, pause time.Duration, env map[string]string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	a := &app{
		stdout: &out, stderr: &errOut, cwd: t.TempDir(),
		getenv:    func(k string) string { return env[k] },
		forge:     func(context.Context, string) (forge.Forge, error) { return f, nil },
		waitGrace: grace, waitPause: pause,
	}
	code := a.prWait(context.Background(), args)
	return result{code, out.String(), errOut.String()}
}

func noChecks(n int) []error {
	var out []error
	for range n {
		out = append(out, fmt.Errorf("gh failed: %w", forge.ErrNoChecks))
	}
	return out
}

func TestWaitForChecksToAppear(t *testing.T) {
	f := &forgetest.Forge{WaitSeq: noChecks(2), Wait: forge.WaitResult{Green: true}}
	r := waitWith(t, f, time.Minute, time.Millisecond, nil, "12")
	if r.code != 0 || r.out != "CI green: PR #12\n" || r.errOut != "" || len(f.Calls) != 3 {
		t.Fatalf("green: %+v, calls %q", r, f.Calls)
	}

	f = &forgetest.Forge{WaitSeq: noChecks(2), Wait: forge.WaitResult{Failed: []forge.Check{{Name: "build"}}}, LogsErr: forge.ErrNoLogs}
	r = waitWith(t, f, time.Minute, time.Millisecond, nil, "12")
	if r.code != 1 || r.out != "CI red: PR #12\nFailed checks:\n  build\n" {
		t.Fatalf("red: %+v", r)
	}
}

func TestWaitNoChecksGivesUp(t *testing.T) {
	f := &forgetest.Forge{WaitErr: noChecks(1)[0]}
	r := waitWith(t, f, 20*time.Millisecond, time.Millisecond, nil, "12")
	if r.code != 2 || r.out != "" || r.errOut != "ci-wait: no checks appeared on PR #12 after waiting 20ms\n" || len(f.Calls) < 2 {
		t.Fatalf("%+v, calls %d", r, len(f.Calls))
	}

	// --run has no checks to wait for.
	f = &forgetest.Forge{WaitErr: noChecks(1)[0]}
	r = waitWith(t, f, time.Minute, time.Millisecond, nil, "--run", "3")
	if r.code != 2 || len(f.Calls) != 1 {
		t.Fatalf("run: %+v, calls %q", r, f.Calls)
	}
}

func TestWaitTimeoutDuringGrace(t *testing.T) {
	f := &forgetest.Forge{WaitErr: noChecks(1)[0]}
	start := time.Now()
	r := waitWith(t, f, time.Minute, time.Minute, map[string]string{"CI_WAIT_TIMEOUT": "1"}, "12")
	if r.code != 2 || r.errOut != "ci-wait: timed out after 1s waiting on PR #12\n" {
		t.Fatalf("%+v", r)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the timeout did not stop the pause")
	}
}

// cutShort is a query the deadline kills: its error does not say so.
type cutShort struct{ forgetest.Forge }

func (*cutShort) WaitChecks(ctx context.Context, _ forge.WaitTarget) (forge.WaitResult, error) {
	<-ctx.Done()
	return forge.WaitResult{}, errors.New("gh failed: killed")
}

func TestWaitTimeoutDuringQuery(t *testing.T) {
	r := waitWith(t, &cutShort{}, time.Minute, time.Millisecond, map[string]string{"CI_WAIT_TIMEOUT": "1"}, "12")
	if r.code != 2 || r.errOut != "ci-wait: timed out after 1s waiting on PR #12\n" {
		t.Fatalf("%+v", r)
	}
}

func TestWaitNoChecksDefaults(t *testing.T) {
	grace, pause := (&app{}).noChecksTimes()
	if grace != 3*time.Minute || pause != 10*time.Second {
		t.Fatalf("grace %v, pause %v; want 3m0s and 10s", grace, pause)
	}
}

func TestWaitUsage(t *testing.T) {
	for _, tc := range []struct {
		env  string
		args []string
	}{
		{"", nil},
		{"", []string{"abc"}},
		{"", []string{"-5"}},
		{"", []string{"0"}},
		{"", []string{"12", "13"}},
		{"", []string{"12", "--run", "3"}},
		{"", []string{"--run"}},
		{"", []string{"--run", "x"}},
		{"", []string{"12", "--watch"}},
		{"", []string{"12", "--repo", "/nonexistent/dir"}},
		{"x", []string{"12"}},
		{"0", []string{"12"}},
		{"-1", []string{"12"}},
	} {
		r := rig(t, t.TempDir(), &forgetest.Forge{Wait: forge.WaitResult{Green: true}},
			map[string]string{"CI_WAIT_TIMEOUT": tc.env}, append([]string{"pr", "wait"}, tc.args...)...)
		if r.code != 2 || !strings.HasPrefix(r.errOut, "ci-wait: ") {
			t.Errorf("pr wait %v (CI_WAIT_TIMEOUT=%q): %+v", tc.args, tc.env, r)
		}
	}
}

func logLines(job string, n int) []forge.LogLine {
	var out []forge.LogLine
	for i := 1; i <= n; i++ {
		out = append(out, forge.LogLine{Job: job, Text: fmt.Sprintf("%s\tstep\tline %d", job, i)})
	}
	return out
}

func TestLogTail(t *testing.T) {
	// One job: the last 40 lines.
	got := logTail(logLines("job", 500))
	if len(got) != 40 || got[0] != "job\tstep\tline 461" || got[39] != "job\tstep\tline 500" {
		t.Fatalf("cap: %d lines, %q .. %q", len(got), got[0], got[len(got)-1])
	}
	// Two jobs share the 40.
	got = logTail(append(logLines("build", 100), logLines("gate", 100)...))
	if len(got) != 40 || got[19] != "build\tstep\tline 100" || got[20] != "gate\tstep\tline 81" {
		t.Fatalf("shared: %q", got)
	}
	// A job's share ends at its last error line.
	logs := []forge.LogLine{{Job: "b", Text: "b\ts\tcompiling"}, {Job: "b", Text: "b\ts\t##[error]boom"}}
	for i := 0; i < 60; i++ {
		logs = append(logs, forge.LogLine{Job: "b", Text: "b\ts\tcleanup"})
	}
	got = logTail(logs)
	if len(got) != 2 || got[1] != "b\ts\t##[error]boom" {
		t.Fatalf("error line: %q", got)
	}
	// More jobs than lines: one each, capped at 40.
	logs = nil
	for i := 0; i < 50; i++ {
		logs = append(logs, logLines(fmt.Sprintf("j%d", i), 3)...)
	}
	if got = logTail(logs); len(got) != 40 {
		t.Fatalf("many jobs: %d lines", len(got))
	}
	if logTail(nil) != nil {
		t.Fatal("empty log")
	}
}

func TestPrWaitDefaultTimeout(t *testing.T) {
	if defaultWaitSecs != 3600 {
		t.Fatalf("defaultWaitSecs = %d, want 3600", defaultWaitSecs)
	}
}

func TestWaitByCommitGoesOnAsRun(t *testing.T) {
	sha := strings.Repeat("AB12", 10)
	f := &forgetest.Forge{CommitRuns: []forge.Run{{ID: 7}}, Wait: forge.WaitResult{Green: true}}
	r := waitWith(t, f, time.Minute, time.Millisecond, nil, "--commit", sha)
	if r != (result{0, "CI green: run 7\n", ""}) {
		t.Fatalf("%+v", r)
	}
	want := []string{"Runs " + strings.ToLower(sha) + " ", "WaitChecks {PR:0 Run:7}"}
	if !slices.Equal(f.Calls, want) {
		t.Fatalf("calls = %q, want %q", f.Calls, want)
	}
}

func TestWaitByCommitLooksAgain(t *testing.T) {
	f := &forgetest.Forge{}
	r := waitWith(t, f, 20*time.Millisecond, time.Millisecond, nil, "--commit", strings.Repeat("a", 64), "--workflow", "ci.yml")
	want := "ci-wait: no run of ci.yml appeared on aaaaaaa after waiting 20ms\n"
	if r != (result{2, "", want}) || len(f.Calls) < 2 {
		t.Fatalf("%+v, calls %d", r, len(f.Calls))
	}
}

func TestWaitByCommitForgeError(t *testing.T) {
	f := &forgetest.Forge{RunsErr: errors.New("gh failed: no")}
	r := waitWith(t, f, time.Minute, time.Millisecond, nil, "--commit", strings.Repeat("a", 40))
	if r != (result{2, "", "ci-wait: gh failed: no\n"}) || len(f.Calls) != 1 {
		t.Fatalf("%+v, calls %q", r, f.Calls)
	}
}

func TestWaitCommitTimeoutDuringPause(t *testing.T) {
	sha := strings.Repeat("ab12", 10)
	start := time.Now()
	r := waitWith(t, &forgetest.Forge{}, time.Minute, time.Minute, map[string]string{"CI_WAIT_TIMEOUT": "1"},
		"--commit", sha, "--workflow", "ci.yml")
	if r != (result{2, "", "ci-wait: timed out after 1s waiting on ci.yml on " + sha[:7] + "\n"}) {
		t.Fatalf("%+v", r)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the timeout did not stop the pause")
	}
}
