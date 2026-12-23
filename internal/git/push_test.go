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
		{"password with a slash", "'http://user:abc/not-a-real-token@h/n.git/' and not-a-real-token",
			"'http://h/n.git/' and <redacted>", []string{"http://user:abc/not-a-real-token@h/n.git"}},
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
		{"http://h/r?t=a%2Db#frag", []string{"a%2Db#frag", "a-b#frag", "a%2Db", "frag"}},
		{"http://h/r?whole", []string{"whole"}},
		{"http://h/r?email=a@b&t=token", []string{"h/r?email=a", "email=a", "token"}},
		{"http://u:ab/cdef?ghij#klmn@h/r", []string{"ab/cdef?ghij#klmn", "cdef", "ghij", "klmn", "ghij#klmn@h/r"}},
		{"ssh://u:abcd/efgh@h/r", []string{"abcd/efgh", "abcd", "efgh"}},
		{"http://not/a-real-token@h/r", []string{"not/a-real-token", "a-real-token"}},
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

// Every separator, alone and in pairs, at every position of a secret.
func TestPushReasonHidesEveryPart(t *testing.T) {
	const fake, separators = "not-a-real-token", "@:/?#"
	secretsToTry := []string{"ab@not-a-real-token/x"}
	for i := 0; i <= len(fake); i++ {
		for _, a := range separators {
			secretsToTry = append(secretsToTry, fake[:i]+string(a)+fake[i:])
			for j := i; j <= len(fake); j++ {
				for _, b := range separators {
					secretsToTry = append(secretsToTry, fake[:i]+string(a)+fake[i:j]+string(b)+fake[j:])
				}
			}
		}
	}
	for _, kind := range []struct{ name, before string }{{"password", "http://user:"}, {"lone user name", "http://"}} {
		failed := 0
		for _, secret := range secretsToTry {
			parts := strings.FieldsFunc(secret, func(r rune) bool { return strings.ContainsRune(separators, r) })
			url := kind.before + secret + "@h.invalid/n.git"
			got := redact(strings.Join(append([]string{url, secret}, parts...), "\n"), []string{url})
			for _, part := range append(parts, secret) {
				if len(part) >= 4 && strings.Contains(got, part) {
					if failed++; failed <= 3 {
						t.Errorf("%s %q: %q is left in %q", kind.name, secret, part, got)
					}
					break
				}
			}
		}
		if failed > 0 {
			t.Errorf("%s: %d of %d cases leak", kind.name, failed, len(secretsToTry))
		}
	}
	t.Logf("%d cases", 2*len(secretsToTry))
}
