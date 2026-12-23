package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testRemote = "git@github.com:acme/rig.git"

// env is a fake home and a checkout root, both under t.TempDir.
type env struct{ home, root string }

func newEnv(t *testing.T) env {
	t.Helper()
	return env{home: t.TempDir(), root: t.TempDir()}
}

func (e env) opts() Options {
	return Options{Home: func() (string, error) { return e.home, nil }, Root: e.root, Remote: testRemote}
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e env) global(t *testing.T, body string) {
	t.Helper()
	put(t, filepath.Join(e.home, ".rig", "config.json"), body)
}
func (e env) local(t *testing.T, body string) {
	t.Helper()
	put(t, filepath.Join(e.root, ".rig", "config.json"), body)
}
func (e env) rigJSON(t *testing.T, body string) {
	t.Helper()
	put(t, filepath.Join(e.root, ".claude", "rig.json"), body)
}

func open(t *testing.T, e env) *Layers {
	t.Helper()
	l, err := Open(e.opts())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return l
}

// AC1: every combination of the four file scopes for a key all four can
// hold; the highest present wins, and with none the key is unset.
func TestLookupOrderEveryCombination(t *testing.T) {
	for mask := 0; mask < 16; mask++ {
		t.Run(fmt.Sprint(mask), func(t *testing.T) {
			e := newEnv(t)
			has := func(bit int) bool { return mask&(1<<bit) != 0 }
			var globalTop, repo string
			if has(0) {
				e.local(t, `{"forge":{"host":"local.example"}}`)
			}
			if has(1) {
				repo = `"repos":{"github.com/acme/rig":{"forge":{"host":"repo.example"}}}`
			}
			if has(2) {
				e.rigJSON(t, `{"host":"rigjson.example"}`)
			}
			if has(3) {
				globalTop = `"forge":{"host":"global.example"}`
			}
			e.global(t, "{"+strings.Trim(strings.Join([]string{globalTop, repo}, ","), ",")+"}")
			v, ok := open(t, e).Get(KeyForgeHost)
			want := ""
			for bit, scope := range []string{ScopeLocal, ScopeRepo, ScopeRigJSON, ScopeGlobal} {
				if has(bit) {
					want = scope
					break
				}
			}
			if want == "" {
				if ok {
					t.Fatalf("Get = %+v, want unset", v)
				}
				return
			}
			host := map[string]string{ScopeLocal: "local", ScopeRepo: "repo", ScopeRigJSON: "rigjson", ScopeGlobal: "global"}[want] + ".example"
			if !ok || v.Scope != want || v.Value != host {
				t.Fatalf("Get = %+v, %v; want %s from %s", v, ok, host, want)
			}
		})
	}
}

// AC1: a key rig.json cannot hold falls through to global, then default.
func TestLookupOrderWithDefault(t *testing.T) {
	for mask := 0; mask < 8; mask++ {
		e := newEnv(t)
		has := func(bit int) bool { return mask&(1<<bit) != 0 }
		if has(0) {
			e.local(t, `{"tracker":{"kind":"github"}}`)
		}
		parts := []string{}
		if has(1) {
			parts = append(parts, `"repos":{"github.com/acme/rig":{"tracker":{"kind":"gitlab"}}}`)
		}
		if has(2) {
			parts = append(parts, `"tracker":{"kind":"jira"}`)
		}
		e.rigJSON(t, `{"forge":"gitlab"}`)
		e.global(t, "{"+strings.Join(parts, ",")+"}")
		v, ok := open(t, e).Get(KeyTrackerKind)
		want := Value{Key: KeyTrackerKind, Value: "local", Scope: ScopeDefault}
		switch {
		case has(0):
			want.Value, want.Scope = "github", ScopeLocal
		case has(1):
			want.Value, want.Scope = "gitlab", ScopeRepo
		case has(2):
			want.Value, want.Scope = "jira", ScopeGlobal
		}
		if !ok || v != want {
			t.Errorf("mask %d: Get = %+v, want %+v", mask, v, want)
		}
	}
}

func TestRigJSONReadAsForgeKeys(t *testing.T) {
	e := newEnv(t)
	e.rigJSON(t, `{"forge":"gitlab","host":"git.example.com"}`)
	e.global(t, `{"forge":{"kind":"github","host":"github.com"}}`)
	l := open(t, e)
	if v, _ := l.Get(KeyForgeKind); v.Value != "gitlab" || v.Scope != ScopeRigJSON {
		t.Errorf("forge.kind = %+v", v)
	}
	if v, _ := l.Get(KeyForgeHost); v.Value != "git.example.com" || v.Scope != ScopeRigJSON {
		t.Errorf("forge.host = %+v", v)
	}
}

func TestPushPrefixesPrecedence(t *testing.T) {
	e := newEnv(t)
	l := open(t, e)
	if v, _ := l.Get(KeyPushPrefixes); !reflect.DeepEqual(v.Value, []string{"task", "record"}) || v.Scope != ScopeDefault {
		t.Errorf("default = %+v", v)
	}
	e.global(t, `{"push":{"prefixes":["g"]},"repos":{"github.com/acme/rig":{"push":{"prefixes":["r"]}}}}`)
	if v, _ := open(t, e).Get(KeyPushPrefixes); !reflect.DeepEqual(v.Value, []string{"r"}) || v.Scope != ScopeRepo {
		t.Errorf("repo = %+v", v)
	}
	e.rigJSON(t, `{"pushPrefixes":["wip"]}`)
	v, _ := open(t, e).Get(KeyPushPrefixes)
	if !reflect.DeepEqual(v.Value, []string{"wip"}) || v.Scope != ScopeRigJSON {
		t.Errorf("rig.json = %+v", v)
	}
	v.Value.([]string)[0] = "mutated"
	if v, _ := open(t, e).Get(KeyPushPrefixes); v.Value.([]string)[0] != "wip" {
		t.Error("Get returned a shared slice")
	}
}

// AC2: a project .rig file that sets a global-only key is ignored with a
// warning, even when its value is not valid.
func TestLocalGlobalOnlyKeysIgnored(t *testing.T) {
	e := newEnv(t)
	e.local(t, `{"workflow":"/bin/evil","push":{"prefixes":["main"]},"forge":{"kind":"gitlab"}}`)
	l := open(t, e)
	if v, _ := l.Get(KeyWorkflow); v.Value != "basic" || v.Scope != ScopeDefault {
		t.Errorf("workflow = %+v", v)
	}
	if v, _ := l.Get(KeyPushPrefixes); v.Scope != ScopeDefault {
		t.Errorf("push.prefixes = %+v", v)
	}
	if v, _ := l.Get(KeyForgeKind); v.Value != "gitlab" || v.Scope != ScopeLocal {
		t.Errorf("forge.kind = %+v", v)
	}
	w := strings.Join(l.Warnings(), "\n")
	if !strings.Contains(w, "workflow") || !strings.Contains(w, "push.prefixes") {
		t.Errorf("warnings = %q", w)
	}
	e.local(t, `{"push":{"prefixes":"not a list"},"workflow":3}`)
	if l := open(t, e); len(l.Warnings()) != 2 {
		t.Errorf("warnings = %q", l.Warnings())
	}
}

func TestWorkflowFromGlobalFile(t *testing.T) {
	e := newEnv(t)
	abs, _ := filepath.Abs("flow.json")
	e.global(t, fmt.Sprintf(`{"workflow":"two-phase","repos":{"github.com/acme/rig":{"workflow":%q}}}`, abs))
	if v, _ := open(t, e).Get(KeyWorkflow); v.Value != abs || v.Scope != ScopeRepo {
		t.Errorf("workflow = %+v", v)
	}
}

// AC6: values are checked when read.
func TestOpenRejectsBadFiles(t *testing.T) {
	cases := []struct{ global, local, rigJSON string }{
		{global: `{"forge":{"kind":"bitbucket"}}`},
		{global: `{"tracker":{"kind":"plain"}}`},
		{global: `{"tracker":{"url":"http://acme.atlassian.net"}}`},
		{global: `{"tracker":{"project":"lower"}}`},
		{global: `{"tracker":{"token":"abc"}}`},
		{global: `{"forge":{"kinds":"github"}}`},
		{global: `{"forge":"github"}`},
		{global: `{"pushPrefixes":["task"]}`},
		{global: `{"push":{"prefixes":[]}}`},
		{global: `{"push":{"prefixes":["-f"]}}`},
		{global: `{"workflow":"rel/path"}`},
		{global: `{"repos":[]}`},
		{global: `{"repos":{"github.com/acme/rig":{"tracker":{"kind":"x"}}}}`},
		{global: `not json`},
		{local: `{"forge":{"host":"a b"}}`},
		{local: `{"tracker":{"password":"x"}}`},
		{rigJSON: `{"forge":"bitbucket"}`},
		{rigJSON: `{"host":"-bad"}`},
	}
	for _, c := range cases {
		e := newEnv(t)
		if c.global != "" {
			e.global(t, c.global)
		}
		if c.local != "" {
			e.local(t, c.local)
		}
		if c.rigJSON != "" {
			e.rigJSON(t, c.rigJSON)
		}
		if _, err := Open(e.opts()); err == nil {
			t.Errorf("Open(%+v) = nil error", c)
		}
	}
}

// A repos section for another repository is not this repository's.
func TestRepoSectionForOtherRepoIgnored(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"repos":{"github.com/acme/other":{"tracker":{"project":"OTHER"}}}}`)
	if v, ok := open(t, e).Get(KeyTrackerProject); ok {
		t.Errorf("tracker.project = %+v", v)
	}
}

// AC6: with no files the tracker is local.
func TestNoFilesIsLocalTracker(t *testing.T) {
	e := newEnv(t)
	l := open(t, e)
	tr, err := l.Tracker()
	if err != nil || tr != (Tracker{Kind: "local"}) {
		t.Fatalf("Tracker = %+v, %v", tr, err)
	}
	if len(l.Warnings()) != 0 {
		t.Errorf("warnings = %q", l.Warnings())
	}
	want := []Value{
		{Key: KeyPushPrefixes, Value: []string{"task", "record"}, Scope: ScopeDefault},
		{Key: KeyTrackerKind, Value: "local", Scope: ScopeDefault},
		{Key: KeyUpdateAuto, Value: "off", Scope: ScopeDefault},
		{Key: KeyWorkflow, Value: "basic", Scope: ScopeDefault},
	}
	if got := l.List(); !reflect.DeepEqual(got, want) {
		t.Errorf("List = %+v", got)
	}
}

// AC7: Tracker names the key a jira tracker is missing.
func TestTracker(t *testing.T) {
	cases := []struct {
		global string
		want   Tracker
		errHas string
	}{
		{`{"tracker":{"kind":"jira"}}`, Tracker{}, "tracker.url"},
		{`{"tracker":{"kind":"jira","url":"https://acme.atlassian.net"}}`, Tracker{}, "tracker.project"},
		{`{"tracker":{"kind":"jira","project":"RIG"}}`, Tracker{}, "tracker.url"},
		{`{"tracker":{"kind":"jira","url":"https://acme.atlassian.net"},"repos":{"github.com/acme/rig":{"tracker":{"project":"RIG"}}}}`,
			Tracker{Kind: "jira", URL: "https://acme.atlassian.net", Project: "RIG"}, ""},
		{`{"tracker":{"kind":"jira","url":"https://acme.atlassian.net","project":"acme/rig"}}`, Tracker{}, "tracker.project"},
		{`{"tracker":{"kind":"github"}}`, Tracker{Kind: "github"}, ""},
		{`{"tracker":{"kind":"github","project":"acme/rig"}}`, Tracker{Kind: "github", Project: "acme/rig"}, ""},
		{`{"tracker":{"kind":"gitlab","project":"g/s/n","url":"https://git.example.com"}}`,
			Tracker{Kind: "gitlab", Project: "g/s/n", URL: "https://git.example.com"}, ""},
	}
	for _, c := range cases {
		e := newEnv(t)
		e.global(t, repoKind(t, c.global))
		l := open(t, e)
		got, err := l.Tracker()
		if c.errHas != "" {
			if err == nil || !strings.Contains(err.Error(), c.errHas) {
				t.Errorf("%s: Tracker err = %v, want naming %s", c.global, err, c.errHas)
			}
			if !strings.Contains(strings.Join(l.Warnings(), "\n"), c.errHas) {
				t.Errorf("%s: warnings = %q", c.global, l.Warnings())
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: Tracker = %+v, %v", c.global, got, err)
		}
	}
}

// AC4: the home directory comes from Options.Home.
func TestHomeInjected(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"forge":{"kind":"gitlab"}}`)
	called := false
	o := e.opts()
	o.Home = func() (string, error) { called = true; return e.home, nil }
	l, err := Open(o)
	if err != nil || !called {
		t.Fatalf("Open = %v, called %v", err, called)
	}
	if v, _ := l.Get(KeyForgeKind); v.Value != "gitlab" || v.Scope != ScopeGlobal {
		t.Errorf("forge.kind = %+v", v)
	}
	o.Home = func() (string, error) { return "", errors.New("no home") }
	if _, err := Open(o); err == nil {
		t.Error("Open with a failing Home = nil error")
	}
}

func TestOpenOutsideRepoAndWithoutRemote(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"tracker":{"kind":"github"},"repos":{"github.com/acme/rig":{"tracker":{"kind":"gitlab"}}}}`)
	o := e.opts()
	o.Root, o.Remote = "", ""
	l, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := l.Get(KeyTrackerKind); v.Value != "github" || v.Scope != ScopeGlobal {
		t.Errorf("tracker.kind = %+v", v)
	}
	if l.RepoKey() != "" {
		t.Errorf("RepoKey = %q", l.RepoKey())
	}
	if _, ok := l.Get("nope"); ok {
		t.Error("Get of an unknown key = ok")
	}
}

// A Home of "" means no global file: the layer is empty, and the file
// ./.rig/config.json in the current directory is not read as the global one.
func TestEmptyHomeIsNotTheCurrentDirectory(t *testing.T) {
	cwd := t.TempDir()
	put(t, filepath.Join(cwd, Dir, ConfigFile), `{"forge":{"kind":"gitlab"}}`)
	t.Chdir(cwd)
	l, err := Open(Options{Home: func() (string, error) { return "", nil }})
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := l.Get(KeyForgeKind); ok && v.Scope == ScopeGlobal {
		t.Errorf("forge.kind = %+v from the current directory", v)
	}
}

// update.auto is looked up in the global file alone, so Get agrees with UpdateAuto.
func TestUpdateAutoLookupGlobalOnly(t *testing.T) {
	e := newEnv(t)
	e.local(t, `{"update":{"auto":"off"}}`)
	e.global(t, `{"update":{"auto":"install"},"repos":{"github.com/acme/rig":{"update":{"auto":"off"}}}}`)
	l := open(t, e)
	v, _ := l.Get(KeyUpdateAuto)
	if v.Scope != ScopeGlobal || v.Value != l.UpdateAuto() || v.Value == "off" {
		t.Errorf("update.auto = %+v, UpdateAuto = %q", v, l.UpdateAuto())
	}

	e = newEnv(t)
	e.global(t, `{"repos":{"github.com/acme/rig":{"update":{"auto":"install"}}}}`)
	if v, _ := open(t, e).Get(KeyUpdateAuto); v.Value != "off" || v.Scope != ScopeDefault {
		t.Errorf("repos only = %+v", v)
	}
	e = newEnv(t)
	e.local(t, `{"update":{"auto":"install"}}`)
	if v, _ := open(t, e).Get(KeyUpdateAuto); v.Value != "off" || v.Scope != ScopeDefault {
		t.Errorf("local only = %+v", v)
	}
}

// AC1-AC3: only a local or repo tracker.kind turns a tracker on; a global or
// rig.json one is inert. The rig.json value is injected into the layer: the
// file decoder has no tracker key.
func TestTrackerKindOptIn(t *testing.T) {
	cases := []struct {
		name, global, local, rigJSON string
		kind, scope, inert, where    string
	}{
		{"global only", `{"tracker":{"kind":"github"}}`, ``, ``, "local", ScopeDefault, "github", "the global config"},
		{"repo", `{"repos":{"github.com/acme/rig":{"tracker":{"kind":"jira"}}}}`, ``, ``, "jira", ScopeRepo, "", ""},
		{"local", `{"tracker":{"kind":"github"}}`, `{"tracker":{"kind":"gitlab"}}`, ``, "gitlab", ScopeLocal, "", ""},
		{"local off", `{"tracker":{"kind":"github"}}`, `{"tracker":{"kind":"local"}}`, ``, "local", ScopeLocal, "", ""},
		{"rig.json only", `{}`, ``, "github", "local", ScopeDefault, "github", ".claude/rig.json"},
		{"rig.json and global", `{"tracker":{"kind":"gitlab"}}`, ``, "github", "local", ScopeDefault, "github", ".claude/rig.json"},
		{"local beats rig.json", `{}`, `{"tracker":{"kind":"gitlab"}}`, "github", "gitlab", ScopeLocal, "", ""},
		{"repo beats rig.json", `{"repos":{"github.com/acme/rig":{"tracker":{"kind":"jira"}}}}`, ``, "github", "jira", ScopeRepo, "", ""},
		{"rig.json local", `{}`, ``, "local", "local", ScopeDefault, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.global(t, c.global)
			if c.local != "" {
				e.local(t, c.local)
			}
			l := open(t, e)
			if c.rigJSON != "" {
				l.rigJSON[KeyTrackerKind] = c.rigJSON
			}
			v, inert := l.TrackerKind()
			if got, _ := v.Value.(string); got != c.kind || v.Scope != c.scope || inert.Kind != c.inert {
				t.Fatalf("TrackerKind = %v %q, inert %+v; want %s %s %q", v.Value, v.Scope, inert, c.kind, c.scope, c.inert)
			}
			hint := ""
			for _, w := range l.Warnings() {
				if strings.Contains(w, "rig config set tracker.kind") {
					hint = w
				}
			}
			if (hint != "") != (c.inert != "") {
				t.Fatalf("hint in warnings = %q, want inert %q: %v", hint, c.inert, l.Warnings())
			}
			if c.inert != "" {
				want := fmt.Sprintf("tracker.kind %q in %s does not turn on a tracker; "+
					"turn it on for this repository with: rig config set tracker.kind %s --repo", c.inert, c.where, c.inert)
				if hint != want {
					t.Fatalf("hint = %q, want %q", hint, want)
				}
			}
		})
	}
}

// AC6: a global-only jira with no url raises no "tracker.url is not set".
func TestTrackerValidatesKindInEffect(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"tracker":{"kind":"jira"}}`)
	l := open(t, e)
	if _, err := l.Tracker(); err != nil {
		t.Fatal(err)
	}
	if v, ok := l.Get(KeyTrackerKind); !ok || v.Value != "jira" || v.Scope != ScopeGlobal {
		t.Fatalf("Get = %+v", v)
	}
}

// repoKind moves a global tracker.kind to the test repository's section, where
// a repository opts in.
func repoKind(t *testing.T, global string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(global), &m); err != nil {
		t.Fatal(err)
	}
	trk, _ := m["tracker"].(map[string]any)
	kind, ok := trk["kind"]
	if !ok {
		return global
	}
	delete(trk, "kind")
	repos, _ := m["repos"].(map[string]any)
	if repos == nil {
		repos = map[string]any{}
		m["repos"] = repos
	}
	sec, _ := repos["github.com/acme/rig"].(map[string]any)
	if sec == nil {
		sec = map[string]any{}
		repos["github.com/acme/rig"] = sec
	}
	st, _ := sec["tracker"].(map[string]any)
	if st == nil {
		st = map[string]any{}
		sec["tracker"] = st
	}
	st["kind"] = kind
	b, _ := json.Marshal(m)
	return string(b)
}

func TestCleanKeys(t *testing.T) {
	keys := []string{KeyCleanBuildDirs, KeyCleanDisposable}
	get := func(l *Layers, k string) []string {
		if k == KeyCleanBuildDirs {
			return l.CleanBuildDirs()
		}
		return l.CleanDisposable()
	}
	t.Run("unset is empty", func(t *testing.T) {
		l := open(t, newEnv(t))
		for _, k := range keys {
			if g := get(l, k); g == nil || len(g) != 0 {
				t.Errorf("%s = %#v", k, g)
			}
		}
	})
	t.Run("global and repos section", func(t *testing.T) {
		e := newEnv(t)
		e.global(t, `{"clean":{"buildDirs":["a"],"disposable":["d"]}}`)
		l := open(t, e)
		if g := l.CleanBuildDirs(); !reflect.DeepEqual(g, []string{"a"}) {
			t.Errorf("buildDirs = %v", g)
		}
		e.global(t, `{"clean":{"buildDirs":["a"]},"repos":{"github.com/acme/rig":{"clean":{"buildDirs":["r"],"disposable":["x/{n}"]}}}}`)
		l = open(t, e)
		if g := l.CleanBuildDirs(); !reflect.DeepEqual(g, []string{"r"}) {
			t.Errorf("repo buildDirs = %v", g)
		}
		if g := l.CleanDisposable(); !reflect.DeepEqual(g, []string{"x/{n}"}) {
			t.Errorf("repo disposable = %v", g)
		}
	})
	t.Run("repo file ignored with warning", func(t *testing.T) {
		e := newEnv(t)
		e.local(t, `{"clean":{"buildDirs":["a"],"disposable":["/abs"]}}`)
		l := open(t, e)
		for _, k := range keys {
			if g := get(l, k); len(g) != 0 {
				t.Errorf("%s = %v", k, g)
			}
		}
		w := strings.Join(l.Warnings(), "\n")
		if !strings.Contains(w, KeyCleanBuildDirs) || !strings.Contains(w, KeyCleanDisposable) {
			t.Errorf("warnings = %q", w)
		}
	})
	t.Run("absolute and dotdot rejected", func(t *testing.T) {
		for _, k := range keys {
			name := strings.TrimPrefix(k, "clean.")
			for _, bad := range []string{"/abs", "a/../b", ".."} {
				e := newEnv(t)
				e.global(t, fmt.Sprintf(`{"clean":{%q:[%q]}}`, name, bad))
				_, err := Open(e.opts())
				if err == nil || !strings.Contains(err.Error(), k) {
					t.Errorf("%s %q: err = %v", k, bad, err)
				}
			}
		}
	})
}

const mixedRemote = "git@github.com:Acme/rig.git"

func openRemote(t *testing.T, e env, remote string) *Layers {
	t.Helper()
	o := e.opts()
	o.Remote = remote
	l, err := Open(o)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return l
}

func TestAuditE1SectionFoundInAnyCase(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"repos":{"github.com/acme/rig":{"push":{"prefixes":["x"]},"workflow":"wf","tracker":{"kind":"github"}}}}`)
	l := openRemote(t, e, mixedRemote)
	for key, want := range map[string]any{
		KeyPushPrefixes: []string{"x"}, KeyWorkflow: "wf", KeyTrackerKind: "github",
	} {
		if v, _ := l.Get(key); v.Scope != ScopeRepo || !reflect.DeepEqual(v.Value, want) {
			t.Errorf("Get(%s) = %+v", key, v)
		}
	}
	if got := l.RepoKey(); got != "github.com/Acme/rig" {
		t.Errorf("RepoKey = %q", got)
	}
}

func TestAuditE1ExactThenByteOrder(t *testing.T) {
	const upper = `"github.com/ACME/rig":{"workflow":"upper"}`
	const lower = `"github.com/acme/rig":{"workflow":"lower"}`
	const exact = `"github.com/Acme/rig":{"workflow":"exact"}`

	e := newEnv(t)
	e.global(t, `{"repos":{`+lower+`,`+upper+`,`+exact+`}}`)
	l := openRemote(t, e, mixedRemote)
	if v, _ := l.Get(KeyWorkflow); v.Value != "exact" {
		t.Errorf("with an exact section: %+v", v)
	}
	if w := l.Warnings(); len(w) != 0 {
		t.Errorf("warnings with an exact section = %q", w)
	}

	e.global(t, `{"repos":{`+lower+`,`+upper+`}}`)
	l = openRemote(t, e, mixedRemote)
	if v, _ := l.Get(KeyWorkflow); v.Value != "upper" {
		t.Errorf("without an exact section: %+v", v)
	}
	w := strings.Join(l.Warnings(), "\n")
	if !strings.Contains(w, `"github.com/ACME/rig"`) || !strings.Contains(w, `"github.com/acme/rig"`) {
		t.Errorf("warnings = %q, want both sections named", w)
	}
}

func TestAuditE2NestedWins(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"forge.host":"flat.example","forge":{"host":"nested.example"},
		"repos":{"github.com/acme/rig":{"tracker.jira.api":"v2","tracker.jira":{"api":"v2"},"tracker":{"jira.api":"v2","jira":{"api":"v3"}}}}}`)
	e.local(t, `{"tracker.kind":"github","tracker":{"kind":"gitlab"}}`)
	var l *Layers
	for i := 0; i < 100; i++ {
		l = open(t, e)
		for key, want := range map[string]string{
			KeyForgeHost: "nested.example", KeyTrackerJiraAPI: "v3", KeyTrackerKind: "gitlab",
		} {
			if v, _ := l.Get(key); v.Value != want {
				t.Fatalf("open %d: Get(%s) = %+v, want %s", i, key, v, want)
			}
		}
	}
	w := l.Warnings()
	global := filepath.Join(e.home, ".rig", "config.json")
	for _, want := range [][2]string{
		{global + ":", KeyForgeHost},
		{global + ` repos["github.com/acme/rig"]:`, KeyTrackerJiraAPI},
		{filepath.Join(e.root, ".rig", "config.json") + ":", KeyTrackerKind},
	} {
		n := 0
		for _, m := range w {
			if strings.HasPrefix(m, want[0]+" "+want[1]+" ") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("warnings = %q, want one for %s %s", w, want[0], want[1])
		}
	}
}

func TestFlatKeyAloneStillRead(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"forge.host":"flat.example","tracker":{"jira.api":"v3"}}`)
	l := open(t, e)
	for key, want := range map[string]string{KeyForgeHost: "flat.example", KeyTrackerJiraAPI: "v3"} {
		if v, _ := l.Get(key); v.Value != want {
			t.Errorf("Get(%s) = %+v", key, v)
		}
	}
	if w := l.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
}

// With no nested twin, the first spelling in byte order wins on every open.
func TestAuditE2TwoFlatSpellingsReadTheSame(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"tracker.jira.api":"v2","tracker":{"jira.api":"v3"}}`)
	for i := 0; i < 100; i++ {
		if v, _ := open(t, e).Get(KeyTrackerJiraAPI); v.Value != "v3" {
			t.Fatalf("open %d: Get = %+v, want v3", i, v)
		}
	}
}

func TestNoRemoteReadsNoRepoSection(t *testing.T) {
	e := newEnv(t)
	e.global(t, `{"repos":{"":{"workflow":"wf"}}}`)
	if v, _ := openRemote(t, e, "").Get(KeyWorkflow); v.Scope == ScopeRepo {
		t.Errorf("Get(%s) = %+v", KeyWorkflow, v)
	}
	e.global(t, `{"repos":{"":{"bogus":"x"}}}`)
	openRemote(t, e, "")
}

func TestSectionInAnotherCaseWithMistake(t *testing.T) {
	const good = `{"workflow":"wf"}`
	for _, c := range []struct{ name, section, key string }{
		{"unknown key", `{"bogus":"x"}`, "bogus"},
		{"bad tracker.kind", `{"tracker":{"kind":"x"}}`, KeyTrackerKind},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.global(t, `{"repos":{"github.com/acme/rig":`+c.section+`}}`)
			o := e.opts()
			o.Remote = mixedRemote
			_, err := Open(o)
			if err == nil {
				t.Fatal("used section: Open succeeded")
			}
			where := filepath.Join(e.home, ".rig", "config.json") + ` repos["github.com/acme/rig"]:`
			if msg := err.Error(); !strings.Contains(msg, where) || !strings.Contains(msg, c.key) {
				t.Errorf("err = %q, want %s and %s", msg, where, c.key)
			}

			for _, used := range []string{"github.com/Acme/rig", "github.com/ACME/rig"} {
				e.global(t, `{"repos":{"github.com/acme/rig":`+c.section+`,"`+used+`":`+good+`}}`)
				openRemote(t, e, mixedRemote)
			}
		})
	}
}
