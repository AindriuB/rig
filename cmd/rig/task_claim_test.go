package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestClaimChildHelper is the process a test claims for: it lives until its
// stdin closes.
func TestClaimChildHelper(t *testing.T) {
	if os.Getenv("RIG_TEST_CLAIM_CHILD") == "" {
		t.Skip("helper process")
	}
	_, _ = io.ReadAll(os.Stdin)
}

// claimChild starts a process to hold a claim; stop ends it and waits.
func claimChild(t *testing.T) (pid int, stop func()) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestClaimChildHelper$")
	cmd.Env = append(os.Environ(), "RIG_TEST_CLAIM_CHILD=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	stop = func() {
		once.Do(func() {
			_ = in.Close()
			_ = cmd.Wait()
		})
	}
	t.Cleanup(stop)
	return cmd.Process.Pid, stop
}

// rigAt is rig with the store clock set to now.
func rigAt(t *testing.T, e *cleanEnv, now time.Time, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &errOut, cwd: e.repo, now: func() time.Time { return now },
		getenv: func(k string) string { return e.env[k] }}
	code := a.run(ctx, args)
	return result{code, out.String(), errOut.String()}
}

func (e *cleanEnv) claim(t *testing.T, args ...string) result {
	t.Helper()
	return rig(t, e.repo, nil, e.env, append([]string{"task", "claim"}, args...)...)
}

// show returns the task's current claim from `task show --json`, nil if none.
func (e *cleanEnv) show(t *testing.T) map[string]any {
	t.Helper()
	r := rig(t, e.repo, nil, e.env, "task", "show", "x", "--format", "json")
	if r.code != 0 {
		t.Fatalf("task show: %+v", r)
	}
	c, _ := oneDoc(t, r.out)["claim"].(map[string]any)
	return c
}

func claimErrCode(t *testing.T, r result) string {
	t.Helper()
	d, _ := oneDoc(t, r.out)["error"].(map[string]any)
	s, _ := d["code"].(string)
	return s
}

func me() string { return strconv.Itoa(os.Getpid()) }

func TestClaimRecordsHolderAndHead(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	r := e.claim(t, "x", "--pid", me(), "--session", "s1", "--json")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	c := e.show(t)
	holder, _ := c["holder"].(string)
	parts := strings.Split(holder, "/")
	if len(parts) != 4 || parts[1] != me() || parts[3] != "s1" || c["sha"] != e.tip {
		t.Fatalf("claim = %v", c)
	}
}

func TestClaimHolderInput(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	child, stop := claimChild(t)
	stop()
	for name, args := range map[string][]string{
		"no pid":    {"x", "--json"},
		"dead pid":  {"x", "--pid", strconv.Itoa(child), "--json"},
		"not a pid": {"x", "--pid", "abc", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			r := e.claim(t, args...)
			if r.code != 1 || claimErrCode(t, r) != "holder-invalid" || e.show(t) != nil {
				t.Fatalf("%+v", r)
			}
		})
	}
	// Flags beat the environment.
	e.env["RIG_CLAIM_PID"], e.env["RIG_CLAIM_SESSION"] = strconv.Itoa(child), "env"
	if r := e.claim(t, "x", "--pid", me(), "--session", "flag"); r.code != 0 {
		t.Fatalf("flags: %+v", r)
	}
	if h, _ := e.show(t)["holder"].(string); !strings.HasSuffix(h, "/flag") || !strings.Contains(h, "/"+me()+"/") {
		t.Fatalf("holder = %s", h)
	}
	// With no flags the environment is used.
	e = newCleanEnv(t, cleanFlow(t, ""), false, false)
	e.env["RIG_CLAIM_PID"], e.env["RIG_CLAIM_SESSION"] = me(), "env"
	if r := e.claim(t, "x"); r.code != 0 {
		t.Fatalf("env: %+v", r)
	}
	if h, _ := e.show(t)["holder"].(string); !strings.HasSuffix(h, "/env") {
		t.Fatalf("holder = %s", h)
	}
}

func TestClaimLiveHolderRefusesHoweverOld(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	old := time.Now().Add(-72 * time.Hour)
	if r := rigAt(t, e, old, "task", "claim", "x", "--pid", me(), "--session", "a"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	id, _ := e.show(t)["id"].(string)
	for name, args := range map[string][]string{
		"claim":     {"x", "--pid", me(), "--session", "b", "--json"},
		"take-over": {"take-over", "x", "--expect", id, "--pid", me(), "--session", "b", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			r := e.claim(t, args...)
			doc, _ := oneDoc(t, r.out)["error"].(map[string]any)
			det, _ := doc["details"].(map[string]any)
			if r.code != 1 || doc["code"] != "claim-held" || det["judgement"] != "live" {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestClaimDeadHolderReplacedAtOnce(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	child, stop := claimChild(t)
	if r := e.claim(t, "x", "--pid", strconv.Itoa(child), "--session", "a"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	oldID, _ := e.show(t)["id"].(string)
	stop()
	if r := e.claim(t, "x", "--pid", me(), "--session", "b"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if c := e.show(t); c["id"] == oldID {
		t.Fatalf("claim not replaced: %v", c)
	}
	log := rig(t, e.repo, nil, e.env, "task", "log", "x", "--json")
	if !strings.Contains(log.out, `"prev": "`+oldID+`"`) {
		t.Fatalf("no event with prev %s:\n%s", oldID, log.out)
	}
}

func TestClaimConcurrentOnDeadHolder(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	child, stop := claimChild(t)
	if r := e.claim(t, "x", "--pid", strconv.Itoa(child), "--session", "a"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	stop()
	var wg sync.WaitGroup
	res := make([]result, 2)
	for i := range res {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i] = e.claim(t, "x", "--pid", me(), "--session", "s"+strconv.Itoa(i), "--json")
		}()
	}
	wg.Wait()
	ok, held := 0, 0
	for _, r := range res {
		switch {
		case r.code == 0:
			ok++
		case r.code == 1 && claimErrCode(t, r) == "claim-held":
			held++
		}
	}
	if ok != 1 || held != 1 {
		t.Fatalf("ok %d held %d: %+v", ok, held, res)
	}
}

func TestClaimUnknownHolderNeedsTakeOver(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	if r := e.claim(t, "x", "--pid", me(), "--session", "a"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	id, _ := e.show(t)["id"].(string)
	// Another home has another machine id, so the holder is unknown to it.
	e.env["HOME"], e.env["USERPROFILE"] = t.TempDir(), ""
	e.env["USERPROFILE"] = e.env["HOME"]
	r := e.claim(t, "x", "--pid", me(), "--session", "b", "--json")
	doc, _ := oneDoc(t, r.out)["error"].(map[string]any)
	det, _ := doc["details"].(map[string]any)
	if r.code != 1 || doc["code"] != "claim-held" || det["judgement"] != "unknown" {
		t.Fatalf("claim: %+v", r)
	}
	if r := e.claim(t, "take-over", "x", "--expect", "stale", "--pid", me(), "--session", "b", "--json"); r.code != 1 || claimErrCode(t, r) != "claim-superseded" {
		t.Fatalf("stale: %+v", r)
	}
	if r := e.claim(t, "take-over", "x", "--expect", id, "--pid", me(), "--session", "b"); r.code != 0 {
		t.Fatalf("take-over: %+v", r)
	}
}

func TestMoveFencedByClaimAfterTakeOver(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	oldID, _ := e.show(t)["id"].(string)
	e.env["HOME"] = t.TempDir()
	e.env["USERPROFILE"] = e.env["HOME"]
	if r := e.claim(t, "take-over", "x", "--expect", oldID, "--pid", me(), "--session", "b"); r.code != 0 {
		t.Fatalf("take-over: %+v", r)
	}
	newID, _ := e.show(t)["id"].(string)
	if r := e.move(t, "merged", "--sha", e.tip, "--claim", oldID); r.code != 1 {
		t.Fatalf("old claim: %+v", r)
	}
	if r := rig(t, e.repo, nil, e.env, "task", "is", "x", "open"); r.code != 0 {
		t.Fatalf("refused move wrote: %+v", r)
	}
	if r := e.move(t, "merged", "--sha", e.tip, "--claim", newID); r.code != 0 {
		t.Fatalf("new claim: %+v", r)
	}
}

func TestClaimRelease(t *testing.T) {
	e := newCleanEnv(t, cleanFlow(t, ""), false, false)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	id, _ := e.show(t)["id"].(string)
	r := e.claim(t, "release", "x", "--claim", "old", "--json")
	if r.code != 1 || claimErrCode(t, r) != "claim-superseded" || e.show(t) == nil {
		t.Fatalf("old id: %+v", r)
	}
	if r := e.claim(t, "release", "x", "--claim", id); r.code != 0 || e.show(t) != nil {
		t.Fatalf("release: %+v", r)
	}
}

func TestMoveReleaseOnRefusal(t *testing.T) {
	releases := func(e *cleanEnv) int {
		return strings.Count(rig(t, e.repo, nil, e.env, "task", "log", "x", "--json").out, `"action": "release"`)
	}
	e := newCleanEnv(t, cleanFlow(t, `["git","rev-parse","--verify","no-such-ref"]`), false, false)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	id, _ := e.show(t)["id"].(string)
	if r := e.move(t, "merged", "--sha", e.tip, "--claim", id); r.code != 1 || e.show(t) == nil {
		t.Fatalf("without the flag: %+v", r)
	}
	if r := e.move(t, "merged", "--sha", e.tip, "--claim", id, "--release-on-refusal"); r.code != 1 {
		t.Fatalf("refused: %+v", r)
	}
	if e.show(t) != nil || releases(e) != 1 {
		t.Fatalf("claim %v, releases %d", e.show(t), releases(e))
	}
	if r := e.move(t, "merged", "--sha", e.tip, "--release-on-refusal"); r.code != 2 {
		t.Fatalf("needs --claim: %+v", r)
	}

	// The release is not stamped with the move's --once key: a retry is
	// refused again, not reported as already done.
	e = newCleanEnv(t, cleanFlow(t, `["git","rev-parse","--verify","no-such-ref"]`), false, false)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	id, _ = e.show(t)["id"].(string)
	for i := 0; i < 2; i++ {
		if r := e.move(t, "merged", "--sha", e.tip, "--claim", id, "--release-on-refusal", "--once", "k"); r.code != 1 {
			t.Fatalf("once run %d: %+v", i, r)
		}
	}

	// A move that succeeds keeps the claim.
	e = newCleanEnv(t, cleanFlow(t, ""), false, false)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	id, _ = e.show(t)["id"].(string)
	if r := e.move(t, "merged", "--sha", e.tip, "--claim", id, "--release-on-refusal"); r.code != 0 {
		t.Fatalf("move: %+v", r)
	}
	if e.show(t) == nil || releases(e) != 0 {
		t.Fatalf("claim %v, releases %d", e.show(t), releases(e))
	}
}

// The release a refused move makes runs inline hooks, as a plain release does.
func TestMoveReleaseOnRefusalRunsHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	log := filepath.Join(t.TempDir(), "hook.log")
	flow := cleanFlow(t, `["git","rev-parse","--verify","no-such-ref"]`)
	b, err := os.ReadFile(flow)
	if err != nil {
		t.Fatal(err)
	}
	argv, _ := json.Marshal([]string{"sh", "-c", `echo $0 >> "$1"`, "{short}", log})
	hook := `"hooks": [{ "on": "kind:*", "run": ` + string(argv) + ` }],
  "transitions"`
	if err := os.WriteFile(flow, []byte(strings.Replace(string(b), `"transitions"`, hook, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newCleanEnv(t, flow, false, false)
	e.claim(t, "x", "--pid", me(), "--session", "a")
	id, _ := e.show(t)["id"].(string)
	before, _ := os.ReadFile(log)
	if r := e.move(t, "merged", "--sha", e.tip, "--claim", id, "--release-on-refusal"); r.code != 1 {
		t.Fatalf("refused: %+v", r)
	}
	after, _ := os.ReadFile(log)
	if strings.Count(string(after), "\n") <= strings.Count(string(before), "\n") || e.show(t) != nil {
		t.Fatalf("hook log %q -> %q, claim %v", before, after, e.show(t))
	}
}

func TestClaimsFeatureAndHarnessNeutral(t *testing.T) {
	r := rig(t, t.TempDir(), nil, nil, "features", "--json")
	if r.code != 0 || !json.Valid([]byte(r.out)) || !strings.Contains(r.out, `"claims"`) {
		t.Fatalf("%+v", r)
	}
}
