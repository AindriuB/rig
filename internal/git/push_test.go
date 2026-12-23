package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/proc"
)

func TestPushReasonChoosesLines(t *testing.T) {
	for _, c := range []struct{ name, stderr, want string }{
		{"missing repository", "fatal: '/x' does not appear to be a git repository\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights\nand the repository exists.\n",
			"fatal: '/x' does not appear to be a git repository\nfatal: Could not read from remote repository."},
		{"rejected", "To /x\n ! [rejected]        task/x -> task/x (fetch first)\nerror: failed to push some refs to '/x'\nhint: Updates were rejected\r\nhint: more\n",
			" ! [rejected]        task/x -> task/x (fetch first)"},
		{"only the summary", "error: failed to push some refs to '/x'\n", "error: failed to push some refs to '/x'"},
		{"To without a ref line, and a carriage return", "To /x\rsomething new\n", "To /x\nsomething new"},
		{"nothing", "\n\n", ""},
	} {
		if got := strings.Join(failureLines(c.stderr, nil), "\n"); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPushReasonCuts(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	got := failureLines(b.String(), nil)
	if len(got) != 21 || got[0] != "(5 earlier lines not shown)" || got[1] != "line 6" || got[20] != "line 25" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("é", 600)
	if got := failureLines(long, nil); len(got) != 1 || got[0] != strings.Repeat("é", 500) {
		t.Errorf("long line: %d lines, %d bytes", len(got), len(got[0]))
	}
	// A secret that straddles the cut is removed first, not left half printed.
	got = failureLines(strings.Repeat("a", 495)+"not-a-real-token", []string{"http://not-a-real-token@h/r"})
	if strings.Contains(got[0], "not-a") {
		t.Errorf("straddling secret: %q", got[0][480:])
	}
}

func TestPushReasonRedacts(t *testing.T) {
	for _, c := range []struct {
		name, in, want string
		urls           []string
	}{
		{"user in any URL", "at 'http://not-a-real-token@h:1/r': no", "at 'http://h:1/r': no", nil},
		{"two @", "ssh://a@b:not-a-real-token@h/r", "ssh://h/r", nil},
		{"query", "'http://h/n.git?private_token=not-a-real-token/' not found", "'http://h/n.git?<redacted>' not found", nil},
		{"password as written and decoded", "a%2Db a-b", "<redacted> <redacted>", []string{"ssh://u:a%2Db@h/r"}},
		{"password with a space", "p: not a token", "p: <redacted>", []string{"http://u:not a token@h/r"}},
		{"http user without a password", "user tok", "user <redacted>", []string{"https://tok:@h/r"}},
		{"ssh user is not a secret", "git@h", "git@h", []string{"ssh://git@h/r"}},
		{"scp-like and paths have none", "git@h:o/r /tmp/r", "git@h:o/r /tmp/r", []string{"git@h:o/r", "/tmp/r"}},
	} {
		if got := redact(c.in, c.urls); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPushReasonTimeoutText(t *testing.T) {
	err := pushError([]byte("one http://not-a-real-token@h/r\n"), proc.ErrTimeout, nil)
	if got := err.Error(); got != "git push: one http://h/r: timed out" || !errors.Is(err, proc.ErrTimeout) {
		t.Errorf("one line: %q", got)
	}
	err = pushError([]byte("one\ntwo\n"), proc.ErrTimeout, nil)
	if got := err.Error(); got != "git push: timed out:\n  one\n  two" {
		t.Errorf("two lines: %q", got)
	}
}

// A push that really runs out of time prints no credential.
func TestPushReasonDeadlineHidesCredentials(t *testing.T) {
	repo, remote := newRepo(t)
	sh(t, repo, "checkout", "-q", "-b", "task/07-foo")
	sh(t, repo, "commit", "-q", "--allow-empty", "-m", "work")
	hook := filepath.Join(repo, ".git", "hooks", "pre-push")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\necho 'http://u:not-a-real-token@h/r' >&2\necho not-a-real-token >&2\nsleep 60\n"
	if err := os.WriteFile(hook, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := Repo{Dir: repo}.Push(short, "origin", "task/07-foo", "http://u:not-a-real-token@h/r", remote)
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if got := err.Error(); strings.Contains(got, "not-a-real-token") || !strings.Contains(got, "<redacted>") {
		t.Errorf("got %q", got)
	}
}
