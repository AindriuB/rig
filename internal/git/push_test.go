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
		if got := strings.Join(failureLines(c.stderr), "\n"); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPushReasonCuts(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	got := failureLines(b.String())
	if len(got) != 21 || got[0] != "(5 earlier lines not shown)" || got[1] != "line 6" || got[20] != "line 25" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("é", 600)
	if got := failureLines(long); len(got) != 1 || got[0] != strings.Repeat("é", 500) {
		t.Errorf("long line: %d lines, %d bytes", len(got), len(got[0]))
	}
	// A secret that straddles the cut is removed first, not left half printed.
	got = failureLines(strings.Repeat("a", 475) + " Authorization: not-a-real-token")
	if strings.Contains(got[0], "not-a") {
		t.Errorf("straddling secret: %q", got[0][470:])
	}
}

func TestPushReasonRedacts(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"user in any URL", "at 'http://not-a-real-token@h:1/r': no", "at 'http://h:1/r': no"},
		{"two @", "ssh://a@b:not-a-real-token@h/r", "ssh://h/r"},
		{"query", "'http://h/n.git?private_token=not-a-real-token/' not found", "'http://h/n.git?<redacted>' not found"},
		{"URL nested in a path", "'http://h/https://not-a-real-token@h.invalid/n.git/' not found",
			"'http://h.invalid/n.git/' not found"},
		{"two URLs in one word", "http://h/a,http://u:not-a-real-token@h/b", "http://h/b"},
		{"URL nested in a query", "http://h/a?x=http://u:not-a-real-token@h/b end", "http://<redacted> end"},
		{"@ inside a query", "'http://h/n.git?email=a@b&t=not-a-real-token' x", "'http://<redacted>' x"},
		{"slash before the @", "'http://u:abc/not-a-real-token@h/r'", "'http://h/r'"},
		{"? before the @", "'http://u:ab?not-a-real-token@h/r'", "'http://<redacted>'"},
		{"# before the @", "'http://not-a-real-token#x@h/r'", "'http://h/r'"},
		{"Authorization header", "=> Send header: Authorization: Basic not-a-real-token\r\nnext",
			"=> Send header: Authorization: <redacted>\r\nnext"},
		{"HTTP/2 authorization header", "[HTTP/2] [1] [authorization: Bearer not-a-real-token]",
			"[HTTP/2] [1] [authorization: <redacted>"},
		{"URL in a header", "authorization: see http://u:not-a-real-token@h/r?x", "authorization: <redacted>"},
	} {
		if got := redact(c.in); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPushReasonTimeoutText(t *testing.T) {
	err := pushError(proc.Result{Stderr: []byte("one http://not-a-real-token@h/r\n")}, proc.ErrTimeout, false)
	if got := err.Error(); got != "git push: one http://h/r: timed out" || !errors.Is(err, proc.ErrTimeout) {
		t.Errorf("one line: %q", got)
	}
	err = pushError(proc.Result{Stderr: []byte("one\ntwo\n")}, proc.ErrTimeout, false)
	if got := err.Error(); got != "git push: timed out:\n  one\n  two" {
		t.Errorf("two lines: %q", got)
	}
}

// The message for an address that holds credentials, as the task file words it.
const fixedMessage = "git's message is not shown, because an address of origin may hold a user name, " +
	`password or token; run "git push" to see it`

// A push that really runs out of time prints only the fixed message.
func TestPushReasonDeadlineHidesCredentials(t *testing.T) {
	repo, remote := newRepo(t)
	sh(t, repo, "checkout", "-q", "-b", "task/07-foo")
	sh(t, repo, "commit", "-q", "--allow-empty", "-m", "work")
	hook := filepath.Join(repo, ".git", "hooks", "pre-push")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	body := "#!/bin/sh\n: > '" + filepath.ToSlash(marker) + "'\necho not-a-real-token >&2\nsleep 60\n"
	if err := os.WriteFile(hook, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := Repo{Dir: repo}.Push(short, "origin", "task/07-foo", []string{remote, "http://u:not-a-real-token@h.invalid/r"})
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if got := err.Error(); got != "git push: "+fixedMessage+": git timed out" {
		t.Errorf("got %q", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the hook did not run: %v", err)
	}
}

func TestPushReasonReadsAddresses(t *testing.T) {
	for want, addresses := range map[bool][]string{
		false: {
			"https://h/p", "https://git@h/p", "HTTP://git@h/p", "ssh://git@h:22/p", "ssh://anyname@h/p",
			"SSH://anyname@h/p", "git+ssh://anyname@h/p", "ssh+git://anyname@h/p", "git://git@h/p",
			"https://h/p%20q", "https://git@h/p%20q", "git@h:p", "anyname@h:o/r", "git@h:p#1", "git@h:",
			"/tmp/r", "../r", "origin.git", `C:\repos\r`, "C:/repos/r", "file:///tmp/r",
		},
		true: {
			// Row 1, a remote helper.
			"foo::bar", "foo::https://h/p",
			// Row 2, a query or an encoded delimiter.
			"https://h/p?t=x", "/tmp/r?x", "https://h/p%40q", "git@h:p%3aq", "/tmp/%2F", "https://h/%3f",
			"https://h/%23", "https://h/%25", "https://h/p#f",
			// Row 3, no plain scheme.
			"1http://h/p", "://h/p", "u@h:x://y", "e:/h://p",
			// Row 5 does not hold.
			"https://token@h/p", "https://Git@h/p", "http://u:pw@h/p", "ssh://u:pw@h/p", "ssh://u:@h/p",
			"ssh://@h/p", "git://name@h/p", "file://name@h/p", "https://h/a@b", "ssh://git@h/a@b",
			"ssh://a@b@h/p", "ssh://a/b@h/p", "ssh://a%20b@h/p", "git@h:a@b",
			// Rows 6 and 7.
			"u:pw@h:p", "token@h/p", "@h:p", "a@b@h:p", "a/b@h:p", "a#b@h:p", "a%b@h:p", "git@:p",
			"e:/pw@h:path", "/tmp/a@b", `C:\a@b`,
		},
	} {
		for _, a := range addresses {
			if got := holdsCredentials(a); got != want {
				t.Errorf("%q: got %v", a, got)
			}
		}
	}
}

// The addresses are built from their secrets, so the test knows which hold one.
// git may run no transport here: a push fails before any connection or lookup.
func TestPushReasonFixedMessage(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	dir, _ := newRepo(t)
	sh(t, dir, "checkout", "-q", "-b", "task/07-foo")
	t.Setenv("GIT_ALLOW_PROTOCOL", "none") // after newRepo, which pushes
	repo := Repo{Dir: dir}
	push := func(address string) string {
		t.Helper()
		sh(t, dir, "config", "remote.origin.url", address)
		urls, err := repo.PushURLs(ctx, "origin")
		if err != nil {
			t.Fatalf("%q: %v", address, err)
		}
		err = repo.Push(ctx, "origin", "task/07-foo", urls)
		if !errors.Is(err, ErrRejected) {
			t.Fatalf("%q: %v", address, err)
		}
		return err.Error()
	}

	// An address with a raw line break never reaches a push. It is written into
	// the file by hand: not every git writes a carriage return that it reads back.
	config := filepath.Join(dir, ".git", "config")
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	refused := func(address string) {
		t.Helper()
		base, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		section := "[remote \"origin\"]\n\turl = \"" + quote.Replace(address) + "\"\n"
		if err := os.WriteFile(config, append(slices.Clone(base), section...), 0o644); err != nil {
			t.Fatal(err)
		}
		if urls, err := repo.PushURLs(ctx, "origin"); !errors.Is(err, ErrLineBreak) {
			t.Fatalf("%q: not refused: %q %v", address, urls, err)
		}
		if err := os.WriteFile(config, base, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sh(t, dir, "remote", "remove", "origin")

	const password, name, token = "not-a-password", "not-a-user", "not-a-real-token"
	forms := []struct {
		before, secret, after string
		held                  bool // false: a name that is no credential there
	}{
		{"http://u:", password, "@127.0.0.1/r", true},
		{"https://u:", password, "@127.0.0.1/r", true},
		{"ssh://u:", password, "@127.0.0.1/r", true},
		{"git://u:", password, "@127.0.0.1/r", true},
		{"file://u:", password, "@127.0.0.1/r", true},
		{"foo::https://u:", password, "@127.0.0.1/r", true},
		{"1http://u:", password, "@127.0.0.1/r", true},
		{"u:", password, "@127.0.0.1:path", true},
		{"u:", password, "@127.0.0.1:x://y", true},
		{"e:/", password, "@127.0.0.1:path", true},
		{"http://", name, "@127.0.0.1/r", true},
		{"https://", token, "@127.0.0.1/r", true},
		{"http://127.0.0.1/r?t=", token, "", true},
		{"foo::http://", token, "@127.0.0.1/r", true},
		{"", token, "@127.0.0.1/r", true},
		{"ssh://", name, "@127.0.0.1/r", false},
		{"git://", name, "@127.0.0.1/r", false},
		{"file://", name, "@127.0.0.1/r", false},
		{"", name, "@127.0.0.1:path", false},
	}
	cases, pushed, broken := 0, 0, 0
	for _, f := range forms {
		for _, sep := range []string{
			"@", ":", "/", "?", "#", "%", "\n", "\r",
			"%40", "%3A", "%2F", "%3F", "%23", "%25", "%0A", "%0D",
		} {
			for i := 0; i <= len(f.secret); i++ {
				address := f.before + f.secret[:i] + sep + f.secret[i:] + f.after
				raw := sep == "\n" || sep == "\r"
				if raw {
					broken++
					refused(address)
				}
				// A ":" in a name makes what follows it a password.
				if !f.held && sep != ":" && sep != "%3A" {
					continue
				}
				cases++
				if !holdsCredentials(address) {
					t.Errorf("called clean: %q", address)
				} else if !raw && cases%31 == 0 {
					pushed++
					if got := push(address); got != "push rejected: "+fixedMessage {
						t.Errorf("%q: got %q", address, got)
					}
				}
			}
		}
	}
	sh(t, dir, "config", "remote.origin.url", "/nowhere/p") // push() replaces it
	for _, address := range []string{"e:/not-a-password@127.0.0.1:path", "u:not-a-password@127.0.0.1:x://y"} {
		if got := push(address); got != "push rejected: "+fixedMessage {
			t.Errorf("%q: got %q", address, got)
		}
	}
	for _, address := range []string{
		"https://127.0.0.1/p", "https://git@127.0.0.1/p", "ssh://git@127.0.0.1:22/p",
		"ssh://anyname@127.0.0.1/p", "git@127.0.0.1:p", "/nowhere/p", `C:\nowhere\p`,
	} {
		if got := push(address); !strings.Contains(got, "not allowed") {
			t.Errorf("%q: want git's reason: %q", address, got)
		}
	}
	t.Logf("%d addresses, %d pushed, %d with a line break", cases, pushed, broken)
}

// A stream cut at rig's limit may end in half a secret.
func TestPushReasonCutStream(t *testing.T) {
	const note = "(git's output was too long; the rest is not shown)"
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
		got := pushError(c.res, &proc.ExitError{Code: 1}, false).Error()
		if got = strings.TrimPrefix(strings.TrimPrefix(got, "push rejected:"), "\n "); strings.TrimPrefix(got, " ") != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// A server's empty line arrives as "remote:" and must not count.
func TestFollowUp155EmptyRemoteLines(t *testing.T) {
	var b strings.Builder
	var want []string
	for i := 1; i <= 13; i++ {
		fmt.Fprintf(&b, "remote:   line %d        \nremote:        \n", i)
		want = append(want, fmt.Sprintf("remote:   line %d", i))
	}
	if got := failureLines(b.String()); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for i := 14; i <= 25; i++ {
		fmt.Fprintf(&b, "remote:\nremote:   line %d\n", i)
		want = append(want, fmt.Sprintf("remote:   line %d", i))
	}
	want = append([]string{"(5 earlier lines not shown)"}, want[5:]...)
	if got := failureLines(b.String()); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
