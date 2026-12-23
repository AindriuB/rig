package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
			"! [rejected]        task/x -> task/x (fetch first)"},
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
		{"http user without a password", "user toke", "user <redacted>", []string{"https://toke:@h/r"}},
		{"ssh user is not a secret", "git@h", "git@h", []string{"ssh://git@h/r"}},
		{"scp-like and paths have none", "git@h:o/r /tmp/r", "git@h:o/r /tmp/r", []string{"git@h:o/r", "/tmp/r"}},
		{"URL nested in a path", "'http://h/https://not-a-real-token@h.invalid/n.git/' not found",
			"'http://h.invalid/n.git/' not found", nil},
		{"two URLs in one word", "http://h/a,http://u:not-a-real-token@h/b", "http://h/b", nil},
		{"URL nested in a query", "http://h/a?x=http://u:not-a-real-token@h/b end", "http://<redacted> end", nil},
		{"@ inside a query", "'http://h/n.git?email=a@b&t=not-a-real-token' x", "'http://<redacted>' x", nil},
		{"slash before the @", "'http://u:abc/not-a-real-token@h/r'", "'http://h/r'", nil},
		{"? before the @", "'http://u:ab?not-a-real-token@h/r'", "'http://<redacted>'", nil},
		{"# before the @", "'http://not-a-real-token#x@h/r'", "'http://h/r'", nil},
		{"user beside a password", "with user 'not-a-real-token'", "with user '<redacted>'",
			[]string{"http://not-a-real-token:x-oauth-basic@h/r"}},
		{"user beside a password, decoded", "user a-bc", "user <redacted>", []string{"https://a%2Dbc:pass@h/r"}},
		{"the user git is public", "git: <pw>", "git: <pw>", []string{"http://git:not-a-real-token@h/r"}},
		{"query value outside a URL", "GET /n.git?private_token=not-a-real-token/info/refs",
			"GET /n.git?private_token=<redacted>/info/refs", []string{"http://h/n.git?a=1&private_token=not-a-real-token"}},
		{"query without =", "GET /n.git?not-a-real-token/x", "GET /n.git?<redacted>/x", []string{"http://h/n.git?not-a-real-token"}},
		{"short query value", "abc 'http://h/r?v=abc'", "abc 'http://h/r?<redacted>'", []string{"http://h/r?v=abc"}},
		{"Authorization header", "=> Send header: Authorization: Basic not-a-real-token\r\nnext",
			"=> Send header: Authorization: <redacted>\r\nnext", nil},
		{"HTTP/2 authorization header", "[HTTP/2] [1] [authorization: Bearer not-a-real-token]",
			"[HTTP/2] [1] [authorization: <redacted>", nil},
		{"placeholder is not rewritten", "a red cat", "a <redacted> cat", []string{"http://u:red@h/r"}},
		{"overlapping occurrences", "ababa", "<redacted>", []string{"ssh://u:aba@h/r"}},
	} {
		if got := redact(c.in, c.urls); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPushReasonChoosesSecrets(t *testing.T) {
	for _, c := range []struct {
		url  string
		want []string
	}{
		{"https://token@h/r", []string{"token"}},
		{"https://tok@h/r", nil},
		{"http://git@h/r", nil},
		{"http://u:git@h/r", []string{"git"}},
		{"ssh://token@h/r", nil},
		{"ssh://u:pw@h/r", []string{"pw"}},
		{"HTTPS://user:pw@h/r", []string{"pw", "user"}},
		{"http://u:a%2Db@h/r", []string{"a%2Db", "a-b"}},
		{"http://h/r?a=long&b=abc&bare", []string{"long"}},
		{"http://h/r?t=ab%2Dcd", []string{"ab%2Dcd", "ab-cd"}},
		{"http://h/r?whole", []string{"whole"}},
		{"foo::https://user@h/r", []string{"user"}},
		{"a::b::HTTP://user:pw@h/r", []string{"pw", "user"}},
		{"foo::ssh://user@h/r", nil},
		{"git@h:o/r", nil},
	} {
		got := secrets([]string{c.url})
		slices.Sort(got)
		got = slices.Compact(got)
		slices.Sort(c.want)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.url, got, c.want)
		}
	}
}

func TestPushReasonTimeoutText(t *testing.T) {
	err := pushError(proc.Result{Stderr: []byte("one http://not-a-real-token@h/r\n")}, proc.ErrTimeout, nil)
	if got := err.Error(); got != "git push: one http://h/r: timed out" || !errors.Is(err, proc.ErrTimeout) {
		t.Errorf("one line: %q", got)
	}
	err = pushError(proc.Result{Stderr: []byte("one\ntwo\n")}, proc.ErrTimeout, nil)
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

// The message an address git may read otherwise gets, as the task file words it.
const fixedMessage = `git's message is not shown, because an address of origin holds an "@", "/", "?" or "#" ` +
	`that may be part of a user name, password or token; write such a character percent-encoded ("@" is %40), ` +
	`or run "git push" to see the message`

func rejected(stderr string, urls ...string) string {
	return pushError(proc.Result{Stderr: []byte(stderr)}, &proc.ExitError{Code: 1}, urls).Error()
}

// Each separator at every position of a password, a lone user name and a query
// value. By the rule, any of them in the userinfo gets the fixed message, and in
// a query only "@" and "#" do; "/" and "?" there are read as the user meant.
func TestPushReasonFixedMessage(t *testing.T) {
	const fake = "not-a-real-token"
	cases := 0
	for _, kind := range []struct {
		name, before, after, fixedFor string
	}{
		{"password", "http://user:", "@h.invalid/n.git", "@/?#"},
		{"lone user name", "http://", "@h.invalid/n.git", "@/?#"},
		{"query value", "http://h.invalid/n.git?t=", "", "@#"},
	} {
		for _, sep := range "@/?#" {
			for i := 0; i <= len(fake); i++ {
				cases++
				secret := fake[:i] + string(sep) + fake[i:]
				url := kind.before + secret + kind.after
				got := rejected("secret "+secret+"\nat '"+url+"'\n", url)
				if strings.ContainsRune(kind.fixedFor, sep) {
					if got != "push rejected: "+fixedMessage {
						t.Errorf("%s %q: got %q", kind.name, secret, got)
					}
				} else if !strings.Contains(got, "secret <redacted>") || strings.Contains(got, secret) {
					t.Errorf("%s %q: want git's reason, hidden: %q", kind.name, secret, got)
				}
			}
		}
	}
	t.Logf("%d cases", cases)
}

func TestPushReasonWhichAddressesGetTheFixedMessage(t *testing.T) {
	for _, c := range []struct {
		name  string
		fixed bool
		urls  []string
	}{
		{"percent-encoded", false, []string{"http://u%40v:a%2Fb%3F%23@h/n.git"}},
		{"an @ in the path", true, []string{"http://h/a@b.git"}},
		{"a # after the first ?", true, []string{"http://h/n.git?a=1#b"}},
		{"a # without a ?", false, []string{"http://h/n.git#b"}},
		{"the second address", true, []string{"/tmp/r", "ssh://u:a/b@h/r"}},
		{"behind a helper", true, []string{"foo::http://u:a?b@h/r"}},
		{"no ://", false, []string{"git@h:o/a@b?c#d"}},
	} {
		got := rejected("the reason\n", c.urls...)
		if want := "push rejected: the reason"; !c.fixed && got != want {
			t.Errorf("%s: got %q", c.name, got)
		} else if c.fixed && got != "push rejected: "+fixedMessage {
			t.Errorf("%s: got %q", c.name, got)
		}
	}
	got := rejected("secret us@er a/b?#\n", "http://us%40er:a%2Fb%3F%23@h/n.git")
	if got != "push rejected: secret <redacted> <redacted>" {
		t.Errorf("decoded: got %q", got)
	}
	err := pushError(proc.Result{Stderr: []byte("not-a-real-token\n")}, proc.ErrTimeout, []string{"http://u:a/not-a-real-token@h/r"})
	if err.Error() != "git push: "+fixedMessage+": timed out" || !errors.Is(err, proc.ErrTimeout) {
		t.Errorf("timeout: got %q", err)
	}
}

// A stream cut at rig's limit may end in half a secret.
func TestPushReasonCutStream(t *testing.T) {
	const note = "(git's output was too long; the rest is not shown)"
	urls := []string{"http://u:not-a-real-token@h/r"}
	for _, c := range []struct {
		name, want string
		res        proc.Result
	}{
		{"stderr", "out\n  one\n  " + note, proc.Result{Stdout: []byte("out\n"),
			Stderr: []byte("one\nsecret not-a-re"), StderrTruncated: true}},
		{"stdout", "one\n  err\n  " + note, proc.Result{Stdout: []byte("one\rsecret not-a-re"),
			StdoutTruncated: true, Stderr: []byte("err")}},
		{"no whole line", note, proc.Result{Stderr: []byte("secret not-a-re"), StderrTruncated: true}},
	} {
		got := pushError(c.res, &proc.ExitError{Code: 1}, urls).Error()
		if got = strings.TrimPrefix(strings.TrimPrefix(got, "push rejected:"), "\n "); strings.TrimPrefix(got, " ") != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
