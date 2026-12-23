package config

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// git runs git in dir with no user or system config and a fixed identity.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// repoEnv is an env whose root is a git repository with one commit.
func repoEnv(t *testing.T) env {
	t.Helper()
	e := newEnv(t)
	git(t, e.root, "init", "-q", "-b", "main")
	put(t, filepath.Join(e.root, "README"), "x\n")
	git(t, e.root, "add", "README")
	git(t, e.root, "commit", "-q", "-m", "first")
	return e
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

func noTemps(t *testing.T, dir string) {
	t.Helper()
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left behind: %s", filepath.Join(dir, e.Name()))
		}
	}
}

// AC3: writes go through a temp file, store nested objects and leave no
// temp file; the layers see the new value at once and after a reopen.
func TestSetWritesNestedAtomically(t *testing.T) {
	e := repoEnv(t)
	l := open(t, e)
	steps := []struct{ scope, key, value string }{
		{ScopeGlobal, KeyTrackerKind, "jira"},
		{ScopeGlobal, KeyTrackerURL, "https://acme.atlassian.net"},
		{ScopeRepo, KeyTrackerProject, "RIG"},
		{ScopeLocal, KeyForgeKind, "gitlab"},
	}
	for _, s := range steps {
		if err := l.Set(s.scope, s.key, s.value); err != nil {
			t.Fatalf("Set(%s, %s): %v", s.scope, s.key, err)
		}
		if v, _ := l.Get(s.key); v.Value != s.value || v.Scope != s.scope {
			t.Errorf("Get(%s) after Set = %+v", s.key, v)
		}
	}
	global := filepath.Join(e.home, ".rig", "config.json")
	want := map[string]any{
		"tracker": map[string]any{"kind": "jira", "url": "https://acme.atlassian.net"},
		"repos":   map[string]any{"github.com/acme/rig": map[string]any{"tracker": map[string]any{"project": "RIG"}}},
	}
	if got := readJSON(t, global); !reflect.DeepEqual(got, want) {
		t.Errorf("global file = %v", got)
	}
	if got := readJSON(t, filepath.Join(e.root, ".rig", "config.json")); !reflect.DeepEqual(got, map[string]any{"forge": map[string]any{"kind": "gitlab"}}) {
		t.Errorf("local file = %v", got)
	}
	noTemps(t, filepath.Dir(global))
	noTemps(t, filepath.Join(e.root, ".rig"))
	tr, err := open(t, e).Tracker()
	if err != nil || tr.Project != "RIG" {
		t.Errorf("Tracker after reopen = %+v, %v", tr, err)
	}
}

func TestSetKeepsOtherContent(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"workflow":"two-phase","push":{"prefixes":["task"]},"repos":{"github.com/acme/other":{"tracker":{"project":"OTHER"}}}}`)
	l := open(t, e)
	if err := l.Set(ScopeGlobal, KeyForgeHost, "github.com"); err != nil {
		t.Fatal(err)
	}
	got := readJSON(t, filepath.Join(e.home, ".rig", "config.json"))
	if got["workflow"] != "two-phase" || got["push"] == nil || got["repos"] == nil {
		t.Errorf("global file lost content: %v", got)
	}
}

func TestUnset(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"forge":{"kind":"gitlab"},"tracker":{"kind":"github"},"repos":{"github.com/acme/rig":{"tracker":{"kind":"jira"}}}}`)
	l := open(t, e)
	for _, s := range []string{ScopeRepo, ScopeGlobal} {
		if err := l.Unset(s, KeyTrackerKind); err != nil {
			t.Fatal(err)
		}
	}
	got := readJSON(t, filepath.Join(e.home, ".rig", "config.json"))
	if !reflect.DeepEqual(got, map[string]any{"forge": map[string]any{"kind": "gitlab"}}) {
		t.Errorf("after Unset = %v", got)
	}
	if v, _ := l.Get(KeyTrackerKind); v.Scope != ScopeDefault {
		t.Errorf("tracker.kind = %+v", v)
	}
	// Not set: no error, and no local directory is created.
	if err := l.Unset(ScopeLocal, KeyForgeHost); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.root, ".rig")); !os.IsNotExist(err) {
		t.Errorf(".rig created by an Unset: %v", err)
	}
}

// AC2 and AC10: Set and Unset refuse the same keys in every scope, and
// write nothing.
func TestSetRefuses(t *testing.T) {
	e := repoEnv(t)
	l := open(t, e)
	for _, scope := range []string{ScopeLocal, ScopeRepo, ScopeGlobal} {
		for _, key := range []string{"tracker.token", "Jira.APIKEY", "x.Password", "forge.auth", "tracker.credential", "a.secret", "forge.key"} {
			if err := l.Set(scope, key, "v"); err == nil || !strings.Contains(err.Error(), "rig login") {
				t.Errorf("Set(%s, %s) = %v", scope, key, err)
			}
		}
		for _, key := range []string{"push.prefixes", "pushPrefixes", "push_prefixes", "workflow", "nope", "forge"} {
			if err := l.Set(scope, key, "basic"); err == nil {
				t.Errorf("Set(%s, %s) = nil", scope, key)
			}
			if err := l.Unset(scope, key); err == nil {
				t.Errorf("Unset(%s, %s) = nil", scope, key)
			}
		}
		for key, v := range map[string]string{
			KeyForgeKind: "bitbucket", KeyTrackerKind: "plain",
			KeyTrackerURL: "http://x.example", KeyTrackerProject: "lower",
		} {
			if err := l.Set(scope, key, v); err == nil {
				t.Errorf("Set(%s, %s, %s) = nil", scope, key, v)
			}
		}
	}
	for _, scope := range []string{ScopeDefault, ScopeRigJSON, ""} {
		if err := l.Set(scope, KeyForgeKind, "github"); err == nil {
			t.Errorf("Set in scope %q = nil", scope)
		}
	}
	if _, err := os.Stat(filepath.Join(e.home, ".rig")); !os.IsNotExist(err) {
		t.Error("a refused Set wrote the global file")
	}
	if _, err := os.Stat(filepath.Join(e.root, ".rig")); !os.IsNotExist(err) {
		t.Error("a refused Set created .rig")
	}
}

func TestSetProjectCheckedAgainstKind(t *testing.T) {
	e := newEnv(t)
	l := open(t, e)
	if err := l.Set(ScopeRepo, KeyTrackerProject, "acme/rig"); err != nil {
		t.Fatalf("project under local tracker: %v", err)
	}
	if err := l.Set(ScopeGlobal, KeyTrackerKind, "jira"); err != nil {
		t.Fatal(err)
	}
	if err := l.Set(ScopeRepo, KeyTrackerProject, "acme/rig"); err == nil {
		t.Error("owner/name accepted for a jira tracker")
	}
	if err := l.Set(ScopeRepo, KeyTrackerProject, "RIG"); err != nil {
		t.Error(err)
	}
}

// AC8: no origin, or one with no repo key, makes the repo scope an error.
func TestRepoScopeNeedsRemote(t *testing.T) {
	for _, remote := range []string{"", "/srv/git/rig.git"} {
		e := newEnv(t)
		o := e.opts()
		o.Remote = remote
		l, err := Open(o)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Set(ScopeRepo, KeyTrackerProject, "RIG"); err == nil {
			t.Errorf("remote %q: Set --repo = nil", remote)
		}
	}
}

func TestLocalScopeNeedsRoot(t *testing.T) {
	e := newEnv(t)
	o := e.opts()
	o.Root = ""
	l, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Set(ScopeLocal, KeyForgeKind, "github"); err == nil {
		t.Error("Set --local outside a repository = nil")
	}
}

func status(t *testing.T, root string) string {
	t.Helper()
	return git(t, root, "status", "--porcelain", "--untracked-files=all")
}

func gitignore(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// AC9: creating .rig adds /.rig/ to .gitignore once and changes nothing
// else.
func TestLocalSetAddsIgnoreLineOnce(t *testing.T) {
	e := repoEnv(t)
	put(t, filepath.Join(e.root, ".gitignore"), "*.log")
	git(t, e.root, "add", ".gitignore")
	git(t, e.root, "commit", "-q", "-m", "ignore")
	if s := status(t, e.root); s != "" {
		t.Fatalf("status before = %q", s)
	}
	l := open(t, e)
	if err := l.Set(ScopeLocal, KeyForgeKind, "github"); err != nil {
		t.Fatal(err)
	}
	if got := status(t, e.root); got != " M .gitignore\n" {
		t.Errorf("status after = %q, want only .gitignore", got)
	}
	if got := gitignore(t, e.root); got != "*.log\n/.rig/\n" {
		t.Errorf(".gitignore = %q", got)
	}
	// A second local set leaves .gitignore alone.
	if err := l.Set(ScopeLocal, KeyForgeHost, "github.com"); err != nil {
		t.Fatal(err)
	}
	if got := gitignore(t, e.root); got != "*.log\n/.rig/\n" {
		t.Errorf(".gitignore after second set = %q", got)
	}
}

func TestLocalSetCreatesGitignore(t *testing.T) {
	e := repoEnv(t)
	if err := open(t, e).Set(ScopeLocal, KeyForgeKind, "github"); err != nil {
		t.Fatal(err)
	}
	if got := status(t, e.root); got != "?? .gitignore\n" {
		t.Errorf("status = %q", got)
	}
	if got := gitignore(t, e.root); got != "/.rig/\n" {
		t.Errorf(".gitignore = %q", got)
	}
}

func TestLocalSetLeavesGitignore(t *testing.T) {
	cases := map[string]func(t *testing.T, e env){
		"already ignored": func(t *testing.T, e env) {
			t.Helper()
			put(t, filepath.Join(e.root, ".gitignore"), "bin/\n.rig/\n")
		},
		"existing .rig with the line removed": func(t *testing.T, e env) {
			t.Helper()
			put(t, filepath.Join(e.root, ".gitignore"), "bin/\n")
			if err := os.Mkdir(filepath.Join(e.root, ".rig"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"tracked .rig/config.json": func(t *testing.T, e env) {
			t.Helper()
			put(t, filepath.Join(e.root, ".gitignore"), "bin/\n")
			e.local(t, `{"forge":{"kind":"gitlab"}}`)
			git(t, e.root, "add", ".rig/config.json")
			git(t, e.root, "commit", "-q", "-m", "share config")
			if err := os.RemoveAll(filepath.Join(e.root, ".rig")); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := repoEnv(t)
			setup(t, e)
			before := gitignore(t, e.root)
			if err := open(t, e).Set(ScopeLocal, KeyForgeKind, "github"); err != nil {
				t.Fatal(err)
			}
			if got := gitignore(t, e.root); got != before {
				t.Errorf(".gitignore = %q, was %q", got, before)
			}
			if v, _ := open(t, e).Get(KeyForgeKind); v.Value != "github" || v.Scope != ScopeLocal {
				t.Errorf("forge.kind = %+v", v)
			}
		})
	}
}

func TestLocalSetRefusesSymlinks(t *testing.T) {
	cases := map[string]func(t *testing.T, e env, outside string){
		"symlinked .gitignore": func(t *testing.T, e env, outside string) {
			t.Helper()
			if err := os.Symlink(outside, filepath.Join(e.root, ".gitignore")); err != nil {
				t.Skip("symlinks unavailable:", err)
			}
		},
		"symlinked .rig directory": func(t *testing.T, e env, outside string) {
			t.Helper()
			if err := os.Mkdir(outside, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(e.root, ".rig")); err != nil {
				t.Skip("symlinks unavailable:", err)
			}
		},
		"symlinked .rig/config.json": func(t *testing.T, e env, outside string) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(e.root, ".rig"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(e.root, ".rig", "config.json")); err != nil {
				t.Skip("symlinks unavailable:", err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := repoEnv(t)
			outside := filepath.Join(t.TempDir(), "victim")
			setup(t, e, outside)
			err := open(t, e).Set(ScopeLocal, KeyForgeKind, "github")
			if err == nil {
				t.Fatal("Set succeeded through a symlink")
			}
			entries, _ := os.ReadDir(filepath.Dir(outside))
			for _, en := range entries {
				if en.Name() == "victim" && en.IsDir() {
					sub, _ := os.ReadDir(outside)
					if len(sub) != 0 {
						t.Errorf("outside directory changed: %v", sub)
					}
				} else if en.Name() != "victim" {
					t.Errorf("unexpected file outside: %s", en.Name())
				}
			}
			if _, err := os.Lstat(outside); err == nil && name != "symlinked .rig directory" {
				t.Errorf("outside target was created")
			}
		})
	}
}

// AC1: update.auto is written only to the global file.
func TestUpdateAutoScopeRefusedOutsideGlobal(t *testing.T) {
	e := repoEnv(t)
	l := open(t, e)
	for _, scope := range []string{ScopeLocal, ScopeRepo} {
		if err := l.Set(scope, KeyUpdateAuto, "notify"); err == nil || !strings.Contains(err.Error(), "--global") {
			t.Errorf("Set(%s) = %v", scope, err)
		}
		if err := l.Unset(scope, KeyUpdateAuto); err == nil || !strings.Contains(err.Error(), "--global") {
			t.Errorf("Unset(%s) = %v", scope, err)
		}
	}
	if _, err := os.Stat(filepath.Join(e.root, ".rig")); !os.IsNotExist(err) {
		t.Error("a refused Set created .rig")
	}
}

func TestUpdateAutoScopeGlobalAllowed(t *testing.T) {
	e := repoEnv(t)
	l := open(t, e)
	if err := l.Set(ScopeGlobal, KeyUpdateAuto, "notify"); err != nil {
		t.Fatal(err)
	}
	if err := l.Unset(ScopeGlobal, KeyUpdateAuto); err != nil {
		t.Fatal(err)
	}
}

func TestCheckLocalFileRefusesLinks(t *testing.T) {
	root := t.TempDir()
	rig := filepath.Join(root, Dir)
	if err := os.MkdirAll(filepath.Join(rig, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckLocalFile(root, "real/new.json"); err != nil {
		t.Fatalf("absent leaf refused: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "missing"), filepath.Join(rig, "dangling.json")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := CheckLocalFile(root, "dangling.json"); err == nil {
		t.Error("dangling leaf link accepted")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(rig, "sub")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := CheckLocalFile(root, "sub/x.json"); err == nil {
		t.Error("symlinked subdirectory accepted")
	}
}

func TestAuditE1WritesGoToTheMatchedSection(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(e.home, ".rig", "config.json")
	e.global(t, `{"repos":{"github.com/acme/rig":{"forge":{"host":"old.example"}}}}`)
	l := openRemote(t, e, mixedRemote)
	if err := l.Set(ScopeRepo, KeyForgeHost, "new.example"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"repos": map[string]any{"github.com/acme/rig": map[string]any{"forge": map[string]any{"host": "new.example"}}}}
	if got := readJSON(t, path); !reflect.DeepEqual(got, want) {
		t.Errorf("after Set = %v", got)
	}
	if err := l.Unset(ScopeRepo, KeyForgeHost); err != nil {
		t.Fatal(err)
	}
	if got := readJSON(t, path); !reflect.DeepEqual(got, map[string]any{}) {
		t.Errorf("after Unset = %v", got)
	}
}

// Every spelling of tracker.jira.api beside an unrelated key, in each file a
// write can reach.
func TestAuditE2WritesLeaveNoFlatSpelling(t *testing.T) {
	const twice = `"tracker.jira.api":"v2","tracker.jira":{"api":"v2"},"tracker":{"jira.api":"v2","jira":{"api":"v2"}},"forge":{"host":"h.example"}`
	const flatOnly = `"tracker.jira.api":"v2","forge":{"host":"h.example"}`
	nested := map[string]any{"jira": map[string]any{"api": "v3"}}
	for _, scope := range []string{ScopeGlobal, ScopeRepo, ScopeLocal} {
		for name, body := range map[string]string{"twice": twice, "flat": flatOnly} {
			for _, op := range []string{"set", "unset"} {
				t.Run(scope+"/"+name+"/"+op, func(t *testing.T) {
					e := repoEnv(t)
					path := filepath.Join(e.home, ".rig", "config.json")
					switch scope {
					case ScopeGlobal:
						e.global(t, "{"+body+"}")
					case ScopeRepo:
						e.global(t, `{"repos":{"github.com/acme/rig":{`+body+`}}}`)
					case ScopeLocal:
						path = filepath.Join(e.root, ".rig", "config.json")
						e.local(t, "{"+body+"}")
					}
					l := open(t, e)
					want := map[string]any{"forge": map[string]any{"host": "h.example"}}
					var err error
					if op == "set" {
						want["tracker"] = nested
						err = l.Set(scope, KeyTrackerJiraAPI, "v3")
					} else {
						err = l.Unset(scope, KeyTrackerJiraAPI)
					}
					if err != nil {
						t.Fatal(err)
					}
					got := readJSON(t, path)
					if scope == ScopeRepo {
						got = got["repos"].(map[string]any)["github.com/acme/rig"].(map[string]any)
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("file = %v, want %v", got, want)
					}
					v, ok := open(t, e).GetIn(scope, KeyTrackerJiraAPI)
					if op == "set" && v.Value != "v3" || op == "unset" && ok {
						t.Errorf("after %s: %+v, %v", op, v, ok)
					}
				})
			}
		}
	}
}

// AC9: an emptied section stays while another differs from it only in case.
func TestAuditE1UnsetLeavesNoCaseTwinInEffect(t *testing.T) {
	const old = `{"push":{"prefixes":["old"]},"forge":{"host":"old.example"}}`
	const set = `{"forge":{"host":"new.example"}}`
	var twin map[string]any
	if err := json.Unmarshal([]byte(old), &twin); err != nil {
		t.Fatal(err)
	}
	empty := map[string]any{}
	for name, c := range map[string]struct {
		body string
		want map[string]any // the file after Unset
	}{
		"exact and twin": {
			`{"repos":{"github.com/acme/rig":` + old + `,"github.com/Acme/rig":` + set + `}}`,
			map[string]any{"repos": map[string]any{"github.com/acme/rig": twin, "github.com/Acme/rig": empty}},
		},
		"two inexact": {
			`{"repos":{"github.com/acme/rig":` + old + `,"github.com/ACME/rig":` + set + `}}`,
			map[string]any{"repos": map[string]any{"github.com/acme/rig": twin, "github.com/ACME/rig": empty}},
		},
		"no twin": {
			`{"repos":{"github.com/Acme/rig":` + set + `,"github.com/acme/other":` + old + `}}`,
			map[string]any{"repos": map[string]any{"github.com/acme/other": twin}},
		},
		"only section": {`{"repos":{"github.com/Acme/rig":` + set + `}}`, empty},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.global(t, c.body)
			if err := openRemote(t, e, mixedRemote).Unset(ScopeRepo, KeyForgeHost); err != nil {
				t.Fatal(err)
			}
			if got := readJSON(t, filepath.Join(e.home, ".rig", "config.json")); !reflect.DeepEqual(got, c.want) {
				t.Errorf("file = %v, want %v", got, c.want)
			}
			l := openRemote(t, e, mixedRemote)
			for _, key := range []string{KeyForgeHost, KeyPushPrefixes} {
				if v, ok := l.GetIn(ScopeRepo, key); ok {
					t.Errorf("%s still in effect: %+v", key, v)
				}
			}
		})
	}
}

func TestAuditE1UnsetOfAnAbsentKeyLeavesTheFile(t *testing.T) {
	for name, body := range map[string]string{
		"twin":       `{"repos":{"github.com/Acme/rig":{},"github.com/acme/rig":{"forge":{"host":"h.example"}}}}`,
		"no twin":    `{"repos":{"github.com/Acme/rig":{}}}`,
		"no section": `{"repos":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.global(t, body)
			if err := openRemote(t, e, mixedRemote).Unset(ScopeRepo, KeyForgeHost); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(e.home, ".rig", "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != body {
				t.Errorf("file rewritten: %s", got)
			}
		})
	}
}
