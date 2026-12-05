//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func startPid(t *testing.T, out string) int {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("pid from %q: %v", out, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

func TestHooksStartReturnsAtOnce(t *testing.T) {
	start := time.Now()
	r := rig(t, t.TempDir(), nil, nil, "hooks", "start", "--", "sleep", "10")
	if r.code != 0 || r.errOut != "" {
		t.Fatalf("exit %d, stderr %q", r.code, r.errOut)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
	pid := startPid(t, r.out)
	time.Sleep(200 * time.Millisecond)
	if syscall.Kill(pid, 0) != nil {
		t.Fatalf("pid %d is not running", pid)
	}
}

func TestHooksStartStripsHookEnv(t *testing.T) {
	t.Setenv("RIG_HOOK_EVENT", "e")
	t.Setenv("RIG_HOOK_TASK", "t")
	t.Setenv("RIG_HOOK_NAME", "n")
	t.Setenv("RIG_WORKFLOW", "w")
	dir := t.TempDir()
	out := filepath.Join(dir, "env")
	r := rig(t, dir, nil, nil, "hooks", "start", "sh", "-c", "env > "+out)
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.errOut)
	}
	var data []byte
	for i := 0; i < 100 && len(data) == 0; i++ {
		time.Sleep(50 * time.Millisecond)
		data, _ = os.ReadFile(out)
	}
	env := string(data)
	if len(data) == 0 || strings.Contains(env, "RIG_HOOK_") {
		t.Fatalf("env %q", env)
	}
	if !strings.Contains(env, "\nPATH=") && !strings.HasPrefix(env, "PATH=") || !strings.Contains(env, "RIG_WORKFLOW=w") {
		t.Fatalf("PATH or RIG_WORKFLOW missing: %q", env)
	}
}

func TestHooksStartErrors(t *testing.T) {
	for _, args := range [][]string{
		{"hooks", "start"},
		{"hooks", "start", "--"},
		{"hooks", "start", "--", "rig-no-such-program"},
	} {
		r := rig(t, t.TempDir(), nil, nil, args...)
		if r.code != 2 || r.out != "" || strings.Count(r.errOut, "\n") != 1 || !strings.HasPrefix(r.errOut, "rig hooks start: ") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, r.code, r.out, r.errOut)
		}
	}
}

func TestHooksStartJSON(t *testing.T) {
	r := rig(t, t.TempDir(), nil, nil, "hooks", "start", "--json", "--", "sleep", "10")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.errOut)
	}
	pid := startPid(t, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(r.out), `{"pid":`), "}"))
	if want := `{"pid":` + strconv.Itoa(pid) + "}\n"; r.out != want {
		t.Fatalf("stdout %q, want %q", r.out, want)
	}
}

func TestHooksUsage(t *testing.T) {
	for _, args := range [][]string{{"hooks"}, {"hooks", "bogus"}} {
		r := rig(t, t.TempDir(), nil, nil, args...)
		if r.code != 2 || r.out != "" || !strings.Contains(r.errOut, "rig hooks start") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, r.code, r.out, r.errOut)
		}
	}
}

// A --json after the child's name belongs to the child, not to rig.
func TestHooksStartChildJSONArgIsNotRigs(t *testing.T) {
	for _, args := range [][]string{
		{"hooks", "start", "rig-no-such-program", "--json"},
		{"hooks", "start", "--", "rig-no-such-program", "--json"},
	} {
		r := rig(t, t.TempDir(), nil, nil, args...)
		if r.code != 2 || r.out != "" || strings.Count(r.errOut, "\n") != 1 || !strings.HasPrefix(r.errOut, "rig hooks start: ") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, r.code, r.out, r.errOut)
		}
	}
}

// A --json before the child program is rig's own, so its errors are documents.
func TestHooksStartOwnJSONArgIsRigs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"hooks", "start", "--json"}, "usage"},
		{[]string{"hooks", "start", "--json", "rig-no-such-program"}, ""},
	} {
		r := rig(t, t.TempDir(), nil, nil, tc.args...)
		if r.code != 2 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, r.code, r.out, r.errOut)
			continue
		}
		if got := errDoc(t, r).Code; tc.code != "" && got != tc.code {
			t.Errorf("%v: code %q, want %q", tc.args, got, tc.code)
		}
	}
}
