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

func TestPushReasonHidesCredentials(t *testing.T) {
	check := func(t *testing.T, repo string) string {
		t.Helper()
		got := pushFails(t, repo)
		if strings.Contains(got, fakeToken) {
			t.Errorf("the token is printed: %q", got)
		}
		return got
	}

	// The server turns the request down before any hook runs.
	for _, c := range []struct {
		name, url string
		status    int // 0 drops the connection
	}{
		{"user name", "http://" + fakeToken + "@HOST/n.git", http.StatusUnauthorized},
		{"query string", "http://HOST/n.git?private_token=" + fakeToken, http.StatusNotFound},
		{"query string, connection dropped", "http://HOST/n.git?private_token=" + fakeToken, 0},
		{"@ inside the query", "http://HOST/n.git?email=a@b&t=" + fakeToken, http.StatusNotFound},
		{"unparsable credential URL", "http://user:" + fakeToken + "@HOST/a%0a.git", http.StatusUnauthorized},
		{"password with a slash", "http://user:abc/" + fakeToken + "@HOST/n.git", http.StatusNotFound},
		{"password with a question mark", "http://user:abc?" + fakeToken + "@HOST/n.git", http.StatusNotFound},
		{"password with a hash", "http://user:abc#" + fakeToken + "@HOST/n.git", http.StatusNotFound},
		{"URL nested in the path", "http://HOST/https://" + fakeToken + "@h.invalid/n.git", http.StatusNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := reasonRepo(t)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			check(t, repo)
		})
	}

	// A hook repeats the URL, the bare secret and its decoded form.
	for _, c := range []struct{ name, userinfo, via, hook string }{
		{"hook prints the URL", "user:" + fakeToken, "url", `echo "$2" >&2`},
		{"hook prints a pushurl", "user:" + fakeToken, "pushurl", `echo "$2"`},
		{"hook prints a rewritten URL", "user:" + fakeToken, "insteadOf", `echo "$2" >&2`},
		{"hook prints the password", "user:" + fakeToken, "url", "echo 'secret " + fakeToken + "' >&2"},
		{"hook prints the password of the second push URL", "user:" + fakeToken, "second pushurl", "echo 'secret " + fakeToken + "' >&2"},
		{"hook prints the decoded password", "user:not%2Da-real-token", "url", "echo 'secret " + fakeToken + "' >&2"},
		{"hook prints the user name", fakeToken, "url", "echo 'user " + fakeToken + "' >&2"},
		{"hook prints an Authorization header", "user:pass", "url", "echo 'Authorization: Basic " + fakeToken + "' >&2"},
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
			writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push", c.hook+"\necho reached-the-hook >&2\nexit 1")
			if got := check(t, repo); !strings.Contains(got, "reached-the-hook") {
				t.Errorf("the hook did not run: %q", got)
			}
		})
	}
}

// git is a user name in both push URLs, beside a password in one.
func TestPushReasonKeepsTheNameGit(t *testing.T) {
	repo, remote := reasonRepo(t)
	at := "@" + gitHTTP(t, remote) + "/" + filepath.Base(remote)
	gitc(t, repo, "config", "--add", "remote.origin.pushurl", "http://git"+at)
	gitc(t, repo, "config", "--add", "remote.origin.pushurl", "http://git:"+fakeToken+at)
	writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push",
		"echo 'run git fetch first' >&2\necho 'secret "+fakeToken+"' >&2\nexit 1")
	got := pushFails(t, repo)
	if !strings.Contains(got, "\n  run git fetch first\n") || strings.Contains(got, fakeToken) {
		t.Errorf("got %q", got)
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
	// The hook repeats the URL git uses and the bare secret.
	for _, via := range []string{"url", "pushurl", "insteadOf", "pushInsteadOf"} {
		t.Run(via+" with credentials", func(t *testing.T) {
			repo, remote := reasonRepo(t)
			gitc(t, repo, "remote", "remove", "origin")
			url := "http://user:" + fakeToken + "@" + gitHTTP(t, remote) + "/" + filepath.Base(remote)
			set := userConfig(t)
			switch via {
			case "url", "pushurl":
				set("remote.origin."+via, url)
			default:
				set("remote.origin.url", "short:r")
				set("url."+url+"."+via, "short:r")
			}
			writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push",
				"echo \"$2\" >&2\necho 'secret "+fakeToken+"' >&2\necho reached-the-hook >&2\nexit 1")
			if got := pushFails(t, repo); strings.Contains(got, fakeToken) || !strings.Contains(got, "reached-the-hook") {
				t.Errorf("got %q", got)
			}
		})
	}
}

// An address git may read otherwise than the user meant: none of git's or a
// hook's text is printed.
func TestPushReasonFixedMessage(t *testing.T) {
	const want = "rig push: task/07-foo: push rejected: git's message is not shown, because an address of origin " +
		`holds an "@", "/", "?" or "#" that may be part of a user name, password or token; write such a character ` +
		`percent-encoded ("@" is %40), or run "git push" to see the message` + "\n"
	for _, c := range []struct{ name, userinfo, path, hook string }{
		{"hook prints the address", "user:abc/" + fakeToken, "", `echo "$2" >&2`},
		{"hook prints the password", "user:abc@" + fakeToken, "", "echo 'secret abc@" + fakeToken + "'"},
		{"second of two addresses", "user:abc?" + fakeToken, "", "echo 'secret " + fakeToken + "' >&2"},
		{"an @ in the path of a valid address", "", "/a@b", "echo reached-the-hook >&2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, remote := reasonRepo(t)
			url := "http://" + c.userinfo + "@HOST/n.git"
			if c.userinfo == "" {
				url = "http://" + gitHTTP(t, remote) + "/" + filepath.Base(remote) + c.path
			}
			if c.name == "second of two addresses" {
				gitc(t, repo, "config", "--add", "remote.origin.pushurl", filepath.ToSlash(remote))
				gitc(t, repo, "config", "--add", "remote.origin.pushurl", url)
			} else {
				gitc(t, repo, "remote", "set-url", "origin", url)
			}
			writeHook(t, filepath.Join(repo, ".git", "hooks"), "pre-push", c.hook+"\nexit 1")
			if got := pushFails(t, repo); got != want {
				t.Errorf("got %q", got)
			}
		})
	}
	// git takes the part before the first "/" for the host, and ssh lowers it.
	t.Run("ssh prints part of it as a host", func(t *testing.T) {
		repo, _ := reasonRepo(t)
		t.Setenv("GIT_SSH_COMMAND", `f() { echo "$@" | tr A-Z a-z >&2; exit 1; }; f`)
		t.Setenv("GIT_SSH_VARIANT", "simple")
		gitc(t, repo, "remote", "set-url", "origin", "ssh://Not-A-Real-Token/x@h.invalid/r")
		if got := pushFails(t, repo); got != want {
			t.Errorf("got %q", got)
		}
	})
}

// git's tracing would print addresses and headers beside the reason.
func TestPushReasonNoTrace(t *testing.T) {
	const want = "rig push: task/07-foo: push rejected: reached-the-hook\n"
	failing := func(t *testing.T) string {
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
