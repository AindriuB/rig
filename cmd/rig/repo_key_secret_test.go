package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/tracker/trackertest"
)

// keyToken is a made-up secret, lower case so that a lower-cased host shows it.
const keyToken = "not-a-real-token"

// Addresses whose repository key, as rig once made it, holds the secret.
var secretAddresses = []string{
	"fakeuser:" + keyToken + "@git.example.invalid:o/r",
	"fakeuser:" + keyToken + "@git.example.invalid/o/r",
	keyToken + ":x-oauth-basic@github.com/o/r",
	"http://fakeuser:12/" + keyToken + "@git.example.invalid/r",
}

// The test binary doubles as gh and glab: it records its arguments and says
// "not logged in". No shell is involved, so this works on every OS.
func init() {
	if log := os.Getenv("RIG_KEY_STUB_LOG"); log != "" {
		f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(strings.Join(os.Args[1:], " ") + "\n")
			_ = f.Close()
		}
		os.Exit(1)
	}
}

// keyEnv is a trkEnv, with a home and git config of its own, whose origin is
// addr. A push goes to the bare repository in bare.
func keyEnv(t *testing.T, addr string, cfg map[string]any) (e *trkEnv, bare string) {
	t.Helper()
	e = newTrkEnv(t, cfg)
	bare = filepath.Join(t.TempDir(), "bare.git")
	gitc(t, e.repo, "init", "-q", "--bare", "-b", "main", bare)
	gitc(t, e.repo, "config", "remote.origin.url", addr)
	gitc(t, e.repo, "config", "remote.origin.pushurl", bare)
	return e, bare
}

func shows(e *trkEnv) string { return e.out.String() + e.err.String() }

func mustHide(t *testing.T, what, got string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(got, s) {
			t.Errorf("%s shows %q: %s", what, s, got)
		}
	}
}

// AC4.
func TestRepoKeySecretConfigRepoScope(t *testing.T) {
	const host = "git.example.invalid"
	unreadable := []string{
		"https://fakeuser:" + keyToken + "^x@" + host + "/r",
		"https://fakeuser:" + keyToken + "#x@" + host + "/r",
		"https://fakeuser:" + keyToken + "%zz@" + host + "/r",
		"https://fakeuser:" + keyToken + "\nx@" + host + "/r",
	}
	nothing := []string{
		"https://" + host + "/?private_token=" + keyToken,
		"u:" + keyToken + "@" + host + ":r",
		"helper::https://fakeuser:" + keyToken + "@" + host + "/r",
	}
	addrs := append(append(append([]string{}, unreadable...), nothing...), secretAddresses...)
	said := map[string]string{}
	for _, addr := range addrs {
		e, _ := keyEnv(t, addr, nil)
		for _, args := range [][]string{
			{"config", "set", "tracker.project", "RIG", "--repo"},
			{"config", "unset", "tracker.project", "--repo"},
		} {
			code := e.run(args...)
			if code != 2 {
				t.Errorf("%q: %v: exit %d: %s", addr, args[:2], code, shows(e))
			}
			mustHide(t, "config "+args[1], shows(e), keyToken, "fakeuser")
			said[addr] = e.err.String()
		}
		if b, err := os.ReadFile(filepath.Join(e.home, ".rig", "config.json")); err == nil {
			t.Errorf("%q: wrote %s", addr, b)
		}
	}
	a, b, c := said[unreadable[0]], said[nothing[0]], said[secretAddresses[0]]
	if a == b || a == c || b == c {
		t.Errorf("errors do not differ:\n%s%s%s", a, b, c)
	}
}

// AC5.
func TestRepoKeySecretOldSectionRefuses(t *testing.T) {
	cases := []struct{ name, addr, section string }{
		{"scp", secretAddresses[0], "fakeuser/" + keyToken + "@git.example.invalid:o/r"},
		{"url", secretAddresses[3], "fakeuser/" + keyToken + "@git.example.invalid/r"},
		{"other case", secretAddresses[0], "FakeUser/" + keyToken + "@git.example.invalid:o/r"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, bare := keyEnv(t, c.addr, nil)
			e.rawGlobalConfig(map[string]any{"repos": map[string]any{
				c.section: map[string]any{"push": map[string]any{"prefixes": []string{"task"}}},
			}})
			for _, args := range [][]string{{"push", "task/07-foo"}, {"task", "list", "--json"}} {
				if code := e.run(args...); code != 2 {
					t.Errorf("%v: exit %d: %s", args, code, shows(e))
				}
				if !strings.Contains(shows(e), "config.json") {
					t.Errorf("%v does not name the file: %s", args, shows(e))
				}
				mustHide(t, args[0], shows(e), keyToken)
			}
			if refs := gitc(t, bare, "for-each-ref"); refs != "" {
				t.Errorf("pushed: %s", refs)
			}

			e.rawGlobalConfig(map[string]any{})
			for _, args := range [][]string{{"push", "task/07-foo"}, {"task", "list", "--json"}} {
				if code := e.run(args...); code != 0 {
					t.Errorf("without the section, %v: exit %d: %s", args, code, shows(e))
				}
			}
		})
	}
}

// AC6.
func TestRepoKeySecretSectionNotAnObject(t *testing.T) {
	cases := []struct {
		name  string
		shown bool
	}{
		{"fakeuser:" + keyToken + "@git.example.invalid/o/r", false},
		{"git.example.invalid/o?private_token=" + keyToken, false},
		{"github.com/acme/other", true},
	}
	for _, c := range cases {
		e, _ := keyEnv(t, "https://github.com/acme/rig", nil)
		e.rawGlobalConfig(map[string]any{"repos": map[string]any{c.name: "x"}})
		if code := e.run("config", "list"); code != 2 || !strings.Contains(shows(e), "must be an object") {
			t.Errorf("%q: exit %d: %s", c.name, code, shows(e))
		}
		if c.shown != strings.Contains(shows(e), c.name) {
			t.Errorf("name %q shown = %t, want %t: %s", c.name, !c.shown, c.shown, shows(e))
		}
		if !c.shown {
			mustHide(t, "config list", shows(e), keyToken)
		}
	}
}

// AC7.
func TestRepoKeySecretInitTemplate(t *testing.T) {
	for _, addr := range secretAddresses {
		e, _ := keyEnv(t, addr, nil)
		for _, args := range [][]string{
			{"init", "--template", "minimal"},
			{"init", "--template", "minimal", "--force", "--json"},
		} {
			if code := e.run(args...); code != 0 {
				t.Fatalf("%q: %v: exit %d: %s", addr, args, code, shows(e))
			}
			mustHide(t, "init", shows(e), keyToken)
		}
	}
}

// AC7.
func TestRepoKeySecretEvalStoresNoRepo(t *testing.T) {
	for _, addr := range secretAddresses {
		e, _ := keyEnv(t, addr, nil)
		wf, err := filepath.Abs(filepath.Join("testdata", "v6-gates.json"))
		if err != nil {
			t.Fatal(err)
		}
		e.envVars["RIG_WORKFLOW"] = wf
		e.envVars["RIG_ACTOR"] = "tester"
		e.runOK("task", "new", "--slug", "x", "--title", "x")
		gitc(t, e.repo, "branch", "task/x")
		sha := gitc(t, e.repo, "rev-parse", "task/x")
		e.runOK("eval", "add", "x", "--stage", "tester", "--verdict", "pass", "--sha", sha)
		got := e.runOK("eval", "list", "x", "--json")
		mustHide(t, "eval list", got, keyToken, `"repo"`)
	}
}

type okTransport struct{}

func (okTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

// AC8.
func TestRepoKeySecretJiraRepoLogin(t *testing.T) {
	for _, addr := range secretAddresses {
		e, _ := keyEnv(t, addr, nil)
		e.rawGlobalConfig(map[string]any{"tracker": map[string]any{"url": "https://jira.example.invalid"}})
		e.a.httpClient = &http.Client{Transport: okTransport{}} // no network
		for _, args := range [][]string{
			{"login", "jira", "--repo", "--user", "a@example.invalid"},
			{"logout", "jira", "--repo"},
		} {
			e.stdin("made-up\n")
			if code := e.run(args...); code != 2 {
				t.Errorf("%q: %v: exit %d: %s", addr, args[:2], code, shows(e))
			}
			mustHide(t, args[0], shows(e), keyToken)
		}
		for kind, s := range e.stores {
			if len(s.m) != 0 {
				t.Errorf("%q: the %s store holds %d entries", addr, kind, len(s.m))
			}
		}
	}
}

// AC9.
func TestRepoKeySecretTrackerNeedsURL(t *testing.T) {
	// The last one names github.com, with the secret in a query and no scheme.
	addrs := append([]string{"github.com:443/o/r?private_token=" + keyToken}, secretAddresses...)
	for _, addr := range addrs {
		for _, project := range []string{"acme/rig", ""} {
			cfg := map[string]any{"kind": "github"}
			if project != "" {
				cfg["project"] = project
			}
			e, _ := keyEnv(t, addr, cfg)
			e.tr = trackertest.New(tracker.Caps{}, nil, nil)
			if code := e.run("tracker", "status"); code != 2 || !strings.Contains(shows(e), "tracker.url") {
				t.Errorf("%q project %q: exit %d: %s", addr, project, code, shows(e))
			}
			if len(e.specs) != 0 {
				t.Errorf("%q project %q: a tracker was built", addr, project)
			}
			mustHide(t, "tracker status", shows(e), keyToken)
		}

		e, _ := keyEnv(t, addr, map[string]any{"kind": "github", "project": "acme/rig", "url": "https://github.com"})
		e.tr = trackertest.New(tracker.Caps{}, nil, nil)
		if code := e.run("tracker", "status"); code != 0 || len(e.specs) != 1 {
			t.Errorf("%q with tracker.url: exit %d: %s", addr, code, shows(e))
		}
		mustHide(t, "tracker status with a url", shows(e), keyToken)
	}
}

// stubForges puts this test binary on PATH as gh and glab.
func stubForges(t *testing.T) (argvLog string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	ext := ""
	if strings.EqualFold(filepath.Ext(self), ".exe") {
		ext = ".exe"
	}
	dir := t.TempDir()
	for _, name := range []string{"gh", "glab"} {
		if err := os.WriteFile(filepath.Join(dir, name+ext), bin, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	argvLog = filepath.Join(t.TempDir(), "argv")
	t.Setenv("RIG_KEY_STUB_LOG", argvLog)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argvLog
}

// AC10. The "#" and "?" origins parse with the token as the host.
func TestRepoKeySecretForgeLogin(t *testing.T) {
	for name, origin := range map[string]string{
		"scp":   keyToken + ":x-oauth-basic@github.com/o/r",
		"hash":  "https://" + keyToken + "#x@github.com/o/r",
		"query": "https://" + keyToken + "?x@github.com/o/r",
	} {
		t.Run(name, func(t *testing.T) {
			argvLog := stubForges(t)
			e, _ := keyEnv(t, origin, nil)
			e.a.secrets = newLoginEnv(t).a.secrets
			for _, args := range [][]string{{"login"}, {"logout", "github"}} {
				e.run(args...)
				mustHide(t, strings.Join(args, " "), shows(e), keyToken)
			}
			// With forge.kind set, a named service takes its host from the origin.
			e.rawGlobalConfig(map[string]any{"forge": map[string]any{"kind": "github"}})
			for _, args := range [][]string{{"login", "github"}, {"logout", "github"}} {
				e.run(args...)
				mustHide(t, strings.Join(args, " ")+" with forge.kind", shows(e), keyToken)
			}
			passed, err := os.ReadFile(argvLog)
			if err != nil {
				t.Fatalf("the stub gh did not run: %v", err)
			}
			mustHide(t, "gh's arguments", string(passed), keyToken)
			for _, argv := range e.ran {
				mustHide(t, "the interactive call", strings.Join(argv, " "), keyToken)
			}
		})
	}
}
