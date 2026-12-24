package main

import (
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeToken = "not-a-real-token"

// reasonRepo is newRepo with a commit on task/07-foo and git cut off from the
// user's config and prompts.
func reasonRepo(t *testing.T) (repo, remote string) {
	t.Helper()
	isolate(t)
	t.Setenv("GIT_ASKPASS", "")
	t.Setenv("SSH_ASKPASS", "")
	repo, remote = newRepo(t)
	gitc(t, repo, "checkout", "-q", "task/07-foo")
	gitc(t, repo, "commit", "-q", "--allow-empty", "-m", "work")
	return repo, remote
}

func writeHook(t *testing.T, dir, name, body string) {
	t.Helper()
	mustMkdir(t, dir)
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// pushFails runs `rig push 07`, wants exit 1 and returns standard error.
func pushFails(t *testing.T, repo string) string {
	t.Helper()
	r := rig(t, repo, nil, nil, "push", "07")
	if r.code != 1 || r.out != "" || !strings.HasPrefix(r.errOut, "rig push: task/07-foo: push rejected:") {
		t.Fatalf("want a failed push: %+v", r)
	}
	return r.errOut
}

func TestPushReasonNoRemoteOrigin(t *testing.T) {
	const want = "rig push: refused: there is no remote called origin; add one with \"git remote add origin <url>\"\n"
	for _, name := range []string{"no remote", "another remote", "a folder called origin"} {
		t.Run(name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			gitc(t, repo, "remote", "remove", "origin")
			target := remote
			switch name {
			case "another remote":
				gitc(t, repo, "remote", "add", "upstream", remote)
			case "a folder called origin":
				target = filepath.Join(repo, "origin")
				gitc(t, repo, "init", "-q", "--bare", target)
			}
			before := gitc(t, target, "for-each-ref")
			r := rig(t, repo, nil, nil, "push", "07")
			if r.code != 2 || r.errOut != want || r.out != "" {
				t.Errorf("%+v", r)
			}
			if after := gitc(t, target, "for-each-ref"); after != before {
				t.Errorf("something arrived: %q", after)
			}
		})
	}
}

func TestPushReasonOriginWithoutURL(t *testing.T) {
	const noURL = "rig push: refused: the remote origin has no URL; set one with \"git remote set-url origin <url>\"\n"
	for _, c := range []struct{ name, config, want string }{
		{"no url key", "[remote \"origin\"]\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n", noURL},
		{"empty url", "[remote \"origin\"]\n\turl = \n", noURL},
		{"url without a value", "[remote \"origin\"]\n\turl\n", "rig push: refused: cannot read the remote origin:"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			gitc(t, repo, "remote", "remove", "origin")
			f, err := os.OpenFile(filepath.Join(repo, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			_, werr := f.WriteString(c.config)
			if cerr := f.Close(); werr != nil || cerr != nil {
				t.Fatal(werr, cerr)
			}
			r := rig(t, repo, nil, nil, "push", "07")
			// git words the end of the third refusal, so only its start is fixed.
			exact := c.want != noURL || r.errOut == noURL
			if r.code != 2 || !strings.HasPrefix(r.errOut, c.want) || !exact || r.out != "" {
				t.Fatalf("%+v", r)
			}
			if refs := gitc(t, remote, "for-each-ref", "refs/heads/task"); refs != "" {
				t.Errorf("something arrived: %q", refs)
			}
			if c.want != noURL && !strings.Contains(r.errOut, "bad config variable 'remote.origin.url'") {
				t.Errorf("git's reason is missing: %q", r.errOut)
			}
		})
	}
}

func TestPushReasonPushURLOnlyIsPushed(t *testing.T) {
	repo, remote := reasonRepo(t)
	gitc(t, repo, "remote", "remove", "origin")
	gitc(t, repo, "config", "remote.origin.pushurl", remote)
	if r := rig(t, repo, nil, nil, "push", "07"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	gitc(t, remote, "rev-parse", "task/07-foo")
}

func TestPushReasonMissingPath(t *testing.T) {
	repo, _ := reasonRepo(t)
	gone := filepath.ToSlash(filepath.Join(t.TempDir(), "gone.git"))
	gitc(t, repo, "remote", "set-url", "origin", gone)
	got := pushFails(t, repo)
	if !strings.Contains(got, "fatal: '"+gone+"' does not appear to be a git repository") ||
		strings.Contains(got, "and the repository exists.") {
		t.Errorf("got %q", got)
	}
}

func TestPushReasonNonFastForward(t *testing.T) {
	repo, _ := reasonRepo(t)
	if r := rig(t, repo, nil, nil, "push", "07"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	gitc(t, repo, "commit", "-q", "--amend", "--allow-empty", "-m", "rewritten")
	got := pushFails(t, repo)
	if !strings.HasPrefix(got, "rig push: task/07-foo: push rejected: ! [rejected]") ||
		!strings.Contains(got, "task/07-foo -> task/07-foo (non-fast-forward)") || strings.Contains(got, "hint:") {
		t.Errorf("got %q", got)
	}
}

func TestPushReasonHookLines(t *testing.T) {
	t.Run("pre-push", func(t *testing.T) {
		repo, _ := reasonRepo(t)
		writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push", "echo from-stdout\necho from-stderr >&2\nexit 1")
		got := pushFails(t, repo)
		for _, want := range []string{"\n  from-stdout\n", "\n  from-stderr\n"} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in %q", want, got)
			}
		}
	})
	t.Run("pre-receive", func(t *testing.T) {
		repo, remote := reasonRepo(t)
		writeHook(t, filepath.Join(remote, "hooks"), "pre-receive", "echo not today >&2\nexit 1")
		got := pushFails(t, repo)
		if !strings.Contains(got, "\n  remote: not today") || !strings.Contains(got, "\n  ! [remote rejected]") {
			t.Errorf("got %q", got)
		}
	})
	t.Run("silent", func(t *testing.T) {
		repo, _ := reasonRepo(t)
		writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push", "exit 1")
		got := pushFails(t, repo)
		if !strings.HasPrefix(got, "rig push: task/07-foo: push rejected: error: failed to push some refs to ") {
			t.Errorf("got %q", got)
		}
	})
}

func TestPushReasonLongOutputIsCut(t *testing.T) {
	repo, _ := reasonRepo(t)
	writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push",
		"i=0\nwhile [ $i -lt 5000 ]; do i=$((i+1)); echo \"line $i\" >&2; done\nexit 1")
	lines := strings.Split(strings.TrimSuffix(pushFails(t, repo), "\n"), "\n")
	if len(lines) != 22 || lines[1] != "  (4980 earlier lines not shown)" || lines[len(lines)-1] != "  line 5000" {
		t.Errorf("%d lines: %q", len(lines), lines)
	}
}

// gitHTTP serves the folder of the bare remote over loopback, with push allowed
// and any credential accepted, so that a push gets as far as its hook.
func gitHTTP(t *testing.T, remote string) (host string) {
	t.Helper()
	gitc(t, remote, "config", "http.receivepack", "true")
	path, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(&cgi.Handler{Path: path, Args: []string{"http-backend"}, Env: []string{
		"GIT_PROJECT_ROOT=" + filepath.Dir(remote), "GIT_HTTP_EXPORT_ALL=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
	}})
	t.Cleanup(s.Close)
	return strings.TrimPrefix(s.URL, "http://")
}

// withheld is all a failed push prints when an address of origin holds credentials.
const withheld = "rig push: task/07-foo: push rejected: git's message is not shown, because an address of origin " +
	"may hold a user name, password or token; run \"git push\" to see it\n"

// failingHook makes pre-push run body and fail; the returned check shows it ran.
func failingHook(t *testing.T, repo, body string) (ran func()) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push",
		": > '"+filepath.ToSlash(marker)+"'\n"+body+"\nexit 1")
	return func() {
		t.Helper()
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("the hook did not run: %v", err)
		}
	}
}

// The server turns the request down before any hook runs.
func TestPushReasonHidesCredentials(t *testing.T) {
	for _, c := range []struct {
		name, url string
		status    int // 0 drops the connection
	}{
		{"user name", "http://" + fakeToken + "@HOST/n.git", http.StatusUnauthorized},
		{"query string", "http://HOST/n.git?private_token=" + fakeToken, http.StatusNotFound},
		{"query string, connection dropped", "http://HOST/n.git?private_token=" + fakeToken, 0},
		{"password", "http://user:" + fakeToken + "@HOST/a%0a.git", http.StatusUnauthorized},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := reasonRepo(t)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if c.status == 0 {
					panic(http.ErrAbortHandler)
				}
				if c.status == http.StatusUnauthorized {
					w.Header().Set("WWW-Authenticate", `Basic realm="t"`)
				}
				w.WriteHeader(c.status)
			}))
			t.Cleanup(s.Close)
			gitc(t, repo, "remote", "set-url", "origin", strings.Replace(c.url, "HOST", strings.TrimPrefix(s.URL, "http://"), 1))
			if got := pushFails(t, repo); got != withheld {
				t.Errorf("got %q", got)
			}
		})
	}
}

// Neither git's text nor a hook's is printed, whatever the hook repeats.
func TestPushReasonFixedMessage(t *testing.T) {
	for _, c := range []struct{ name, userinfo, via string }{
		{"url", "user:" + fakeToken, "url"},
		{"pushurl", "user:" + fakeToken, "pushurl"},
		{"rewritten url", "user:" + fakeToken, "insteadOf"},
		{"second of two addresses", "user:" + fakeToken, "second pushurl"},
		{"lone user name", fakeToken, "url"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			url := "http://" + c.userinfo + "@" + gitHTTP(t, remote) + "/" + filepath.Base(remote)
			switch c.via {
			case "url":
				gitc(t, repo, "remote", "set-url", "origin", url)
			case "pushurl":
				gitc(t, repo, "config", "remote.origin.pushurl", url)
			case "second pushurl":
				gitc(t, repo, "config", "--add", "remote.origin.pushurl", filepath.ToSlash(remote))
				gitc(t, repo, "config", "--add", "remote.origin.pushurl", url)
			case "insteadOf":
				gitc(t, repo, "remote", "set-url", "origin", "short:r")
				gitc(t, repo, "config", "url."+url+".insteadOf", "short:r")
			}
			ran := failingHook(t, repo, "echo \"$2\"\necho 'secret "+fakeToken+"' >&2")
			if got := pushFails(t, repo); got != withheld {
				t.Errorf("got %q", got)
			}
			ran()
		})
	}
}

// For a clean origin git's and the hook's text is shown, without what another
// URL or an Authorization header in it holds.
func TestPushReasonHidesInAnyText(t *testing.T) {
	repo, _ := reasonRepo(t)
	ran := failingHook(t, repo, "echo 'at http://user:"+fakeToken+"@h.invalid/r?t="+fakeToken+"' >&2\n"+
		"echo 'Authorization: Basic "+fakeToken+"' >&2")
	got := pushFails(t, repo)
	if !strings.Contains(got, "\n  at http://h.invalid/r?<redacted>\n  Authorization: <redacted>\n") {
		t.Errorf("got %q", got)
	}
	ran()
}

// The name git alone is public; a password beside it is not.
func TestPushReasonTheNameGit(t *testing.T) {
	for name, c := range map[string]struct{ userinfo, want string }{
		"alone":           {"git", "rig push: task/07-foo: push rejected: reached-the-hook\n"},
		"with a password": {"git:" + fakeToken, withheld},
	} {
		t.Run(name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			gitc(t, repo, "remote", "set-url", "origin",
				"http://"+c.userinfo+"@"+gitHTTP(t, remote)+"/"+filepath.Base(remote))
			ran := failingHook(t, repo, "echo reached-the-hook >&2")
			if got := pushFails(t, repo); got != c.want {
				t.Errorf("got %q", got)
			}
			ran()
		})
	}
}

// userConfig makes a fresh file the user's git config and returns a setter for it.
func userConfig(t *testing.T) (set func(key, value string)) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", file)
	return func(key, value string) {
		t.Helper()
		gitc(t, filepath.Dir(file), "config", "--file", file, key, value)
	}
}

func TestPushReasonOriginInUserConfig(t *testing.T) {
	t.Run("pushed", func(t *testing.T) {
		repo, remote := reasonRepo(t)
		gitc(t, repo, "remote", "remove", "origin")
		userConfig(t)("remote.origin.url", filepath.ToSlash(remote))
		if r := rig(t, repo, nil, nil, "push", "07"); r.code != 0 {
			t.Fatalf("%+v", r)
		}
		gitc(t, remote, "rev-parse", "task/07-foo")
	})
	// git takes an empty URL, or the word origin, for a folder of that name.
	for _, c := range []struct {
		name        string
		user, local [][2]string // key and value of remote.origin
		upstream    bool
	}{
		{name: "empty url", user: [][2]string{{"url", ""}}},
		{name: "empty pushurl", user: [][2]string{{"pushurl", ""}}},
		{name: "empty url beside another remote", user: [][2]string{{"url", ""}}, upstream: true},
		{name: "url origin", user: [][2]string{{"url", "origin"}}},
		{name: "pushurl origin beside a url", user: [][2]string{{"url", "REMOTE"}, {"pushurl", "origin"}}},
		{name: "url origin twice", local: [][2]string{{"url", "origin"}, {"url", "origin"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			gitc(t, repo, "remote", "remove", "origin")
			set := userConfig(t)
			for _, kv := range c.user {
				set("remote.origin."+kv[0], strings.Replace(kv[1], "REMOTE", filepath.ToSlash(remote), 1))
			}
			for _, kv := range c.local {
				gitc(t, repo, "config", "--add", "remote.origin."+kv[0], kv[1])
			}
			if c.upstream {
				gitc(t, repo, "remote", "add", "upstream", remote)
			}
			folder := filepath.Join(repo, "origin")
			gitc(t, repo, "init", "-q", "--bare", folder)
			r := rig(t, repo, nil, nil, "push", "07")
			const want = "rig push: refused: the remote origin has no URL; set one with \"git remote set-url origin <url>\"\n"
			if r.code != 2 || r.errOut != want || r.out != "" {
				t.Errorf("%+v", r)
			}
			for _, target := range []string{folder, remote} {
				if refs := gitc(t, target, "for-each-ref", "refs/heads/task"); refs != "" {
					t.Errorf("something arrived: %q", refs)
				}
			}
		})
	}
	// A failed push reads the address from that config too.
	for _, c := range []struct{ name, via, userinfo, want string }{
		{"url with credentials", "url", "user:" + fakeToken + "@", withheld},
		{"pushurl with credentials", "pushurl", "user:" + fakeToken + "@", withheld},
		{"insteadOf with credentials", "insteadOf", "user:" + fakeToken + "@", withheld},
		{"pushInsteadOf with credentials", "pushInsteadOf", "user:" + fakeToken + "@", withheld},
		{"url without credentials", "url", "", "rig push: task/07-foo: push rejected: reached-the-hook\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			gitc(t, repo, "remote", "remove", "origin")
			url := "http://" + c.userinfo + gitHTTP(t, remote) + "/" + filepath.Base(remote)
			set := userConfig(t)
			switch c.via {
			case "url", "pushurl":
				set("remote.origin."+c.via, url)
			default:
				set("remote.origin.url", "short:r")
				set("url."+url+"."+c.via, "short:r")
			}
			ran := failingHook(t, repo, "echo reached-the-hook >&2")
			if got := pushFails(t, repo); got != c.want {
				t.Errorf("got %q", got)
			}
			ran()
		})
	}
}

// git's tracing would print addresses and headers beside the reason.
func TestPushReasonNoTrace(t *testing.T) {
	const want = "rig push: task/07-foo: push rejected: reached-the-hook\n"
	failing := func(t *testing.T) string {
		t.Helper()
		repo, remote := reasonRepo(t)
		gitc(t, repo, "remote", "set-url", "origin", "http://"+gitHTTP(t, remote)+"/"+filepath.Base(remote))
		writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push", "echo reached-the-hook >&2\nexit 1")
		return repo
	}
	for _, name := range []string{"GIT_TRACE", "GIT_TRACE_CURL", "GIT_CURL_VERBOSE", "GIT_TRACE2", "trace2.normalTarget"} {
		t.Run(name, func(t *testing.T) {
			repo := failing(t)
			if strings.HasPrefix(name, "GIT_") {
				t.Setenv(name, "1")
			} else {
				userConfig(t)(name, "1")
			}
			if got := pushFails(t, repo); got != want {
				t.Errorf("got %q", got)
			}
		})
	}
	for _, name := range []string{"GIT_TRACE", "GIT_TRACE2"} {
		t.Run(name+" to /dev/stderr", func(t *testing.T) {
			repo := failing(t)
			t.Setenv(name, "/dev/stderr")
			if got := pushFails(t, repo); got != want {
				t.Errorf("got %q", got)
			}
		})
	}
	// A hook that runs git inherits the push's environment.
	t.Run("GIT_TRACE_WORKING_TREE_ENCODING", func(t *testing.T) {
		repo := failing(t)
		t.Setenv("GIT_TRACE_WORKING_TREE_ENCODING", filepath.Join(t.TempDir(), "trace"))
		writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push",
			"echo \"target $GIT_TRACE_WORKING_TREE_ENCODING\" >&2\nexit 1")
		if got := pushFails(t, repo); got != "rig push: task/07-foo: push rejected: target 0\n" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("GIT_TRACE to a file", func(t *testing.T) {
		repo := failing(t)
		file := filepath.Join(t.TempDir(), "trace")
		t.Setenv("GIT_TRACE", file)
		if got := pushFails(t, repo); got != want {
			t.Errorf("got %q", got)
		}
		// rig's other git calls write there; the push must not.
		if b, err := os.ReadFile(file); err != nil || strings.Contains(string(b), "--no-follow-tags") {
			t.Errorf("err=%v trace=%s", err, b)
		}
	})
}

// A line break in an address is refused before git push, and no part of it is printed.
func TestPushReasonLineBreak(t *testing.T) {
	const refusal = "rig push: refused: the address of the remote origin has a line break in it; set it again with \"git remote "
	repo, remote := reasonRepo(t)
	gitc(t, repo, "remote", "remove", "origin")
	// Local pushes work, so that one could arrive; no address here is connected to.
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	local := filepath.Join(repo, ".git", "config")
	user := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", user)
	base, err := os.ReadFile(local)
	if err != nil {
		t.Fatal(err)
	}
	// Written by hand: not every git writes a carriage return that it reads back.
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	section := func(kv [][2]string) string {
		s := "[remote \"origin\"]\n"
		for _, p := range kv {
			s += "\t" + p[0] + " = \"" + quote.Replace(p[1]) + "\"\n"
		}
		return s
	}
	check := func(t *testing.T, key string, inUser, inRepo [][2]string) {
		t.Helper()
		if err := os.WriteFile(user, []byte(section(inUser)), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(local, []byte(string(base)+section(inRepo)), 0o644); err != nil {
			t.Fatal(err)
		}
		want := refusal + "set-url origin <url>\"\n"
		if key == "pushurl" {
			want = refusal + "set-url --push origin <url>\"\n"
		}
		if r := rig(t, repo, nil, nil, "push", "07"); r.code != 2 || r.errOut != want || r.out != "" {
			t.Errorf("%q %q: %+v", inUser, inRepo, r)
		}
		if refs := gitc(t, remote, "for-each-ref", "refs/heads/task"); refs != "" {
			t.Fatalf("something arrived: %q", refs)
		}
	}
	// SECRET marks the password or token; a break goes before, inside and after it.
	forms := []string{
		"http://u:SECRET@127.0.0.1/r", "http://u:SECRET@127.0.0.1:1/r", "http://SECRET@127.0.0.1/r",
		"ssh://u:SECRET@127.0.0.1/r", "ssh://u:SECRET@127.0.0.1:22/r",
		"u:SECRET@127.0.0.1:path", "u:SECRET@127.0.0.1:22/path",
	}
	half := len(fakeToken) / 2
	for _, br := range []string{"\n", "\r"} {
		for _, form := range forms {
			for _, address := range []string{
				strings.Replace(form, "SECRET", br+fakeToken, 1),
				strings.Replace(form, "SECRET", fakeToken[:half]+br+fakeToken[half:], 1),
				strings.Replace(form, "SECRET", fakeToken+br, 1),
				strings.Replace(form, "SECRET", fakeToken, 1) + br,
			} {
				for _, key := range []string{"url", "pushurl"} {
					check(t, key, nil, [][2]string{{key, address}})
				}
			}
		}
	}
	clean := filepath.ToSlash(remote)
	broken := "http://u:" + fakeToken + "\n@127.0.0.1/r"
	for _, c := range []struct {
		name, key      string
		inUser, inRepo [][2]string
	}{
		{"second url", "url", nil, [][2]string{{"url", clean}, {"url", broken}}},
		{"second pushurl", "pushurl", nil, [][2]string{{"pushurl", clean}, {"pushurl", broken}}},
		{"url beside a clean pushurl", "url", nil, [][2]string{{"url", broken}, {"pushurl", clean}}},
		{"user's url", "url", [][2]string{{"url", broken}}, nil},
		{"user's url beside a clean one", "url", [][2]string{{"url", broken}}, [][2]string{{"url", clean}}},
		{"user's pushurl beside a clean url", "pushurl", [][2]string{{"pushurl", broken}}, [][2]string{{"url", clean}}},
	} {
		t.Run(c.name, func(t *testing.T) { check(t, c.key, c.inUser, c.inRepo) })
	}
}

// GIT_CONFIG redirects `git config` alone, not the push, so the check ignores it.
func TestPushReasonIgnoresGitConfigVariable(t *testing.T) {
	for _, c := range []struct {
		name, suffix, want string
		code               int
	}{
		{"pushed", "", "", 0},
		{"line break", "\n", "rig push: refused: the address of the remote origin has a line break in it; set it again with \"git remote set-url origin <url>\"\n", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			gitc(t, repo, "remote", "remove", "origin")
			userConfig(t)("remote.origin.url", filepath.ToSlash(remote)+c.suffix)
			empty := filepath.Join(t.TempDir(), "empty")
			if err := os.WriteFile(empty, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG", empty)
			if r := rig(t, repo, nil, nil, "push", "07"); r.code != c.code || r.errOut != c.want {
				t.Fatalf("%+v", r)
			}
			arrived := gitc(t, remote, "for-each-ref", "refs/heads/task") != ""
			if arrived != (c.code == 0) {
				t.Errorf("arrived: %v", arrived)
			}
		})
	}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, werr := f.WriteString(text)
	if cerr := f.Close(); werr != nil || cerr != nil {
		t.Fatal(werr, cerr)
	}
}

// git prefers a group of remotes to the remote of the same name.
func TestPushReasonRemoteGroup(t *testing.T) {
	const want = "rig push: refused: a group of remotes is also called origin, and git would push to that group; " +
		"rename or remove remotes.origin in your git config\n"
	for _, c := range []struct {
		name, group     string
		inUser, noOrig  bool
		brokenOriginURL bool
	}{
		{name: "in the repository", group: "origin = member"},
		{name: "in the user's config", group: "origin = member", inUser: true},
		{name: "without a remote origin", group: "origin = member", noOrig: true},
		{name: "in the user's config without a remote origin", group: "origin = member", inUser: true, noOrig: true},
		{name: "empty", group: "origin ="},
		{name: "no value", group: "origin"},
		{name: "beside an address with a line break", group: "origin = member", brokenOriginURL: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			member := filepath.Join(t.TempDir(), "member.git")
			gitc(t, repo, "init", "-q", "--bare", member)
			gitc(t, repo, "remote", "add", "member", filepath.ToSlash(member))
			if c.noOrig {
				gitc(t, repo, "remote", "remove", "origin")
			}
			if c.brokenOriginURL {
				gitc(t, repo, "remote", "set-url", "origin", "/nowhere\n")
			}
			file := filepath.Join(repo, ".git", "config")
			if c.inUser {
				file = filepath.Join(t.TempDir(), "gitconfig")
				t.Setenv("GIT_CONFIG_GLOBAL", file)
			}
			appendFile(t, file, "[remotes]\n\t"+c.group+"\n")
			r := rig(t, repo, nil, nil, "push", "07")
			if r.code != 2 || r.errOut != want || r.out != "" {
				t.Errorf("%+v", r)
			}
			for _, target := range []string{remote, member} {
				if refs := gitc(t, target, "for-each-ref", "refs/heads/task"); refs != "" {
					t.Errorf("something arrived: %q", refs)
				}
			}
		})
	}
	t.Run("another name", func(t *testing.T) {
		repo, remote := reasonRepo(t)
		gitc(t, repo, "config", "remotes.originals", "origin")
		if r := rig(t, repo, nil, nil, "push", "07"); r.code != 0 {
			t.Fatalf("%+v", r)
		}
		gitc(t, remote, "rev-parse", "task/07-foo")
	})
}

func TestPushReasonOldRemotesFileIsPushed(t *testing.T) {
	repo, remote := reasonRepo(t)
	gitc(t, repo, "remote", "remove", "origin")
	mustMkdir(t, filepath.Join(repo, ".git", "remotes"))
	appendFile(t, filepath.Join(repo, ".git", "remotes", "origin"), "URL: "+filepath.ToSlash(remote)+"\n")
	if r := rig(t, repo, nil, nil, "push", "07"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	gitc(t, remote, "rev-parse", "task/07-foo")
}

// git quotes the base of a broken rewrite rule in its reason.
func TestPushReasonRefusalHidesURL(t *testing.T) {
	repo, _ := reasonRepo(t)
	appendFile(t, filepath.Join(repo, ".git", "config"),
		"[url \"http://u:"+fakeToken+"@127.0.0.1/\"]\n\tinsteadOf\n")
	r := rig(t, repo, nil, nil, "push", "07")
	if r.code != 2 || !strings.HasPrefix(r.errOut, "rig push: refused: cannot read the remote origin:") ||
		!strings.Contains(r.errOut, "url.http://127.0.0.1/.insteadof") || strings.Contains(r.errOut, fakeToken) || r.out != "" {
		t.Errorf("%+v", r)
	}
}

func TestFollowUp155PushEmptyRemoteLines(t *testing.T) {
	repo, remote := reasonRepo(t)
	writeHook(t, filepath.Join(remote, "hooks"), "pre-receive",
		"i=0\nwhile [ $i -lt 12 ]; do i=$((i+1)); echo \"reason $i\" >&2; echo >&2; done\nexit 1")
	got := pushFails(t, repo)
	if !strings.Contains(got, "\n  remote: reason 1\n") || strings.Contains(got, "earlier lines not shown") {
		t.Errorf("got %q", got)
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.TrimSpace(l) == "remote:" {
			t.Errorf("an empty line is printed: %q", got)
			break
		}
	}
}
