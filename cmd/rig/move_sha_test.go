package main

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
	"github.com/AindriuB/rig/internal/workflow"
)

// shaMoves is a task whose moves take a sha: open, first and second in turn,
// then gated, which wants the sha recorded entering first, or free.
type shaMoves struct {
	t    *testing.T
	a    *app
	st   store.Store
	wf   *workflow.Workflow
	task store.Task
}

func newShaMoves(t *testing.T, repo string) *shaMoves {
	t.Helper()
	file := filepath.Join(t.TempDir(), "shas.json")
	err := os.WriteFile(file, []byte(`{
  "name": "shas", "version": 1, "initial": "open", "branch": "task/{short}-{slug}",
  "states": {
    "open":   { "action": "start" },
    "first":  { "action": "go" },
    "second": { "action": "finish" },
    "gated":  { "final": true },
    "free":   { "final": true }
  },
  "transitions": [
    { "from": "open", "to": "first", "takes": "sha" },
    { "from": "first", "to": "second", "takes": "sha" },
    { "from": ["first", "second"], "to": "gated", "takes": "sha", "gates": [{ "shaIs": "first" }] },
    { "from": ["first", "second"], "to": "free", "takes": "sha" }
  ]
}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	wf, _, err := workflow.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	st := memstore.New(store.Options{Now: tick()})
	a, _ := workApp(t, st)
	a.cwd = repo
	a.getenv = func(k string) string {
		if k == "RIG_WORKFLOW" {
			return file
		}
		return ""
	}
	task, err := st.CreateTask(ctx, store.NewTask{Slug: "s", Title: "S", Initial: "open", Workflow: store.WorkflowRef{Name: wf.Name, Version: wf.Version}})
	if err != nil {
		t.Fatal(err)
	}
	return &shaMoves{t: t, a: a, st: st, wf: wf, task: task}
}

// stored enters the state first with text recorded as typed, as an older rig did.
func (m *shaMoves) stored(text string) {
	m.t.Helper()
	_, err := m.st.Update(ctx, m.task.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		tr := workflow.Transition{From: []string{"open"}, To: "first", Takes: workflow.TakesSha}
		return m.wf.Events(cur, "", tr, "first", workflow.Args{Sha: text})
	})
	if err != nil {
		m.t.Fatal(err)
	}
}

// move runs `rig task move <to> --sha <text>`, which must succeed, and returns
// what it recorded and whether it warned.
func (m *shaMoves) move(to, text string) (recorded string, warned bool) {
	m.t.Helper()
	code, _, errOut := runIn(m.a, "task", "move", m.task.Short, to, "--sha", text)
	if code != 0 {
		m.t.Fatalf("move to %s --sha %s: exit %d %s", to, text, code, errOut)
	}
	warned = strings.Count(errOut, "not a full commit id") == 1 && strings.Count(errOut, "\n") == 1
	if !warned && errOut != "" {
		m.t.Fatalf("move to %s --sha %s: stderr %q", to, text, errOut)
	}
	got, err := m.st.Task(ctx, m.task.ID)
	if err != nil {
		m.t.Fatal(err)
	}
	return got.Shas[to], warned
}

// moves is move with the outcome checked.
func (m *shaMoves) moves(to, text, want string, wantWarn bool) {
	m.t.Helper()
	if got, warned := m.move(to, text); got != want || warned != wantWarn {
		m.t.Errorf("move to %s --sha %s: recorded %q, warned %v; want %q, %v", to, text, got, warned, want, wantWarn)
	}
}

func emptyCommit(t *testing.T, repo, message string) string {
	t.Helper()
	gitc(t, repo, "commit", "-q", "--allow-empty", "-m", message)
	return gitc(t, repo, "rev-parse", "HEAD")
}

// shortID is an abbreviation of id with two letters or more, so that it has an
// uppercase and a mixed-case form.
func shortID(id string) string {
	n := 8
	for !strings.ContainsAny(id[:n], "abcdef") || strings.ToUpper(id[:n]) == mixedCase(id[:n]) {
		n++
	}
	return id[:n]
}

// mixedCase is s with only its first letter in uppercase.
func mixedCase(s string) string {
	i := strings.IndexAny(s, "abcdef")
	return s[:i] + strings.ToUpper(s[i:i+1]) + s[i+1:]
}

func sha256Commit(t *testing.T) (repo, id string) {
	t.Helper()
	repo = t.TempDir()
	if out, err := exec.CommandContext(context.Background(), "git", "init", "-q", "--object-format=sha256", repo).CombinedOutput(); err != nil {
		t.Skipf("git lacks sha256 support: %v %s", err, out)
	}
	return repo, emptyCommit(t, repo, "c")
}

// An older rig stored the text as typed; the same text still passes shaIs.
func TestMoveShaEdgeSHA256Stored(t *testing.T) {
	repo, id := sha256Commit(t)
	for _, tc := range []struct {
		name, text, want string
		warn             bool
	}{
		{"41", id[:41], id, false},
		{"50", id[:50], id, false},
		{"63", id[:63], id, false},
		{"40 upper", strings.ToUpper(id[:40]), strings.ToUpper(id[:40]), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newShaMoves(t, repo)
			m.stored(tc.text)
			m.moves("gated", tc.text, tc.want, tc.warn)
		})
	}
}

// A ref named like an abbreviation of y, but at x, is what git resolves.
func TestMoveShaEdgeRefNamedLikeID(t *testing.T) {
	for kind, create := range map[string][]string{
		"branch":        {"branch"},
		"tag":           {"tag"},
		"annotated tag": {"tag", "-a", "-m", "t"},
	} {
		for _, packed := range []bool{false, true} {
			name := kind + " loose"
			if packed {
				name = kind + " packed"
			}
			t.Run(name, func(t *testing.T) {
				repo, _ := newRepo(t)
				x, y := emptyCommit(t, repo, "x"), emptyCommit(t, repo, "y")
				text := strings.ToUpper(shortID(y))
				gitc(t, repo, append(create, text, x)...)
				if packed {
					gitc(t, repo, "pack-refs", "--all")
				}
				m := newShaMoves(t, repo)
				m.moves("first", text, text, true)
				m.moves("gated", text, text, true)
			})
		}
	}
}

// The text named y at the first move and names x at the second.
func TestMoveShaEdgeRefMadeBetween(t *testing.T) {
	repo, _ := newRepo(t)
	x, y := emptyCommit(t, repo, "x"), emptyCommit(t, repo, "y")
	text := strings.ToUpper(shortID(y))
	m := newShaMoves(t, repo)
	m.moves("first", text, y, false)
	gitc(t, repo, "branch", text, x)
	gitc(t, repo, "pack-refs", "--all")
	if code, _, errOut := runIn(m.a, "task", "move", m.task.Short, "gated", "--sha", text); code != 1 || !strings.Contains(errOut, "is not the sha recorded entering first") {
		t.Errorf("exit %d %s, want a shaIs refusal", code, errOut)
	}
}

func TestMoveShaEdgeCaseWithoutRef(t *testing.T) {
	repo, _ := newRepo(t)
	id := emptyCommit(t, repo, "y")
	for name, text := range map[string]string{
		"upper": strings.ToUpper(shortID(id)),
		"mixed": mixedCase(shortID(id)),
	} {
		t.Run(name, func(t *testing.T) {
			newShaMoves(t, repo).moves("first", text, id, false)
		})
	}
}

// Whether git finds a loose ref that differs only in case depends on the file
// system, so both safe outcomes pass on every platform.
func TestMoveShaEdgeRefInOtherCase(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ref, arg func(string) string
		packed   bool
	}{
		{"upper ref loose", strings.ToUpper, strings.ToLower, false},
		{"upper ref packed", strings.ToUpper, strings.ToLower, true},
		{"lower ref loose", strings.ToLower, strings.ToUpper, false},
		{"lower ref packed", strings.ToLower, strings.ToUpper, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, _ := newRepo(t)
			x, y := emptyCommit(t, repo, "x"), emptyCommit(t, repo, "y")
			gitc(t, repo, "branch", tc.ref(shortID(y)), x)
			if tc.packed {
				gitc(t, repo, "pack-refs", "--all")
			}
			text := tc.arg(shortID(y))
			got, warned := newShaMoves(t, repo).move("first", text)
			if (got != y || warned) && (got != text || !warned) {
				t.Errorf("--sha %s recorded %q, warned %v; y is %s, x is %s", text, got, warned, y, x)
			}
		})
	}
}

// The second move runs in a repository without the commit.
func TestMoveShaEdgeCommitMissing(t *testing.T) {
	with, _ := newRepo(t)
	without, _ := newRepo(t)
	id := emptyCommit(t, with, "only here")
	for name, text := range map[string]string{
		"lower": shortID(id),
		"upper": strings.ToUpper(shortID(id)),
	} {
		t.Run(name, func(t *testing.T) {
			m := newShaMoves(t, with)
			m.moves("first", text, id, false)
			m.a.cwd = without
			m.moves("gated", text, id, false)
		})
	}
}

// No commit in the repository has the text's id; the recorded ids decide.
func TestMoveShaEdgeRecordedIDs(t *testing.T) {
	repo, _ := newRepo(t)
	one, two := "cafe1234"+strings.Repeat("0", 32), "cafe1234"+strings.Repeat("1", 32)
	long := one + strings.Repeat("0", 24)
	for _, tc := range []struct {
		name, first, second, text, want string
		warn                            bool
	}{
		{"two ids", one, two, "cafe1234", "cafe1234", true},
		{"one id twice", one, one, "cafe1234", one, false},
		{"longer text picks one", one, two, "CAFE12341", two, false},
		{"no id", one, two, "cafe1235", "cafe1235", true},
		{"3 characters", one, one, "caf", "caf", true},
		{"full id in upper case", one, two, strings.ToUpper(one), one, false},
		{"40 upper of 64", long, long, strings.ToUpper(long[:40]), strings.ToUpper(long[:40]), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newShaMoves(t, repo)
			m.moves("first", tc.first, tc.first, false)
			m.moves("second", tc.second, tc.second, false)
			m.moves("free", tc.text, tc.want, tc.warn)
		})
	}
}

// A short id an older rig stored is not a commit id to record.
func TestMoveShaEdgeStoredShortID(t *testing.T) {
	repo, _ := newRepo(t)
	m := newShaMoves(t, repo)
	m.stored("cafe1234")
	m.moves("free", "cafe12", "cafe12", true)
}

// ambiguousRepo makes a repository with two commits whose ids start with d0bc,
// or only the first of them.
func ambiguousRepo(t *testing.T, both bool) (repo string, ids []string) {
	t.Helper()
	// Fixed dates fix the ids: these two messages give d0bcd59d... and d0bc8f1f...
	t.Setenv("GIT_AUTHOR_DATE", "1700000000 +0000")
	t.Setenv("GIT_COMMITTER_DATE", "1700000000 +0000")
	repo = t.TempDir()
	gitc(t, repo, "init", "-q", "--object-format=sha1", repo)
	messages := []string{"127", "519"}
	if !both {
		messages = messages[:1]
	}
	for _, message := range messages {
		gitc(t, repo, "checkout", "-q", "--orphan", "b"+message)
		ids = append(ids, emptyCommit(t, repo, message))
		if ids[len(ids)-1][:4] != "d0bc" {
			t.Fatalf("%v do not start with d0bc", ids)
		}
	}
	return repo, ids
}

// storeObject stores a loose object of the kind whose id starts with d0bc,
// counting up the number at the end of its content until one does.
func storeObject(t *testing.T, repo, kind, content string) {
	t.Helper()
	for i := 0; ; i++ {
		data := fmt.Sprintf("%s%d\n", content, i)
		sum := sha1.Sum(fmt.Appendf(nil, "%s %d\x00%s", kind, len(data), data))
		if sum[0] != 0xd0 || sum[1] != 0xbc {
			continue
		}
		file := filepath.Join(t.TempDir(), "object")
		if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if id := gitc(t, repo, "hash-object", "-w", "-t", kind, file); !strings.HasPrefix(id, "d0bc") {
			t.Fatalf("%s %s does not start with d0bc", kind, id)
		}
		return
	}
}

func ambiguousWarning(text, id string) string {
	return fmt.Sprintf("rig task move: warning: --sha %q fits more than one commit; recorded as %s, the one already recorded on the task\n", text, id)
}

// warns runs a move that must succeed, record want and print exactly stderr.
func (m *shaMoves) warns(to, text, want, stderr string, flags ...string) (stdout string) {
	m.t.Helper()
	code, out, errOut := runIn(m.a, append([]string{"task", "move", m.task.Short, to, "--sha", text}, flags...)...)
	if code != 0 || errOut != stderr {
		m.t.Errorf("move to %s --sha %s: exit %d, stderr %q; want 0, %q", to, text, code, errOut, stderr)
	}
	got, err := m.st.Task(ctx, m.task.ID)
	if err != nil {
		m.t.Fatal(err)
	}
	if got.Shas[to] != want {
		m.t.Errorf("move to %s --sha %s recorded %q, want %q", to, text, got.Shas[to], want)
	}
	return out
}

// Two commits of the repository share the text, one of them recorded.
func TestMoveShaEdgeAmbiguous(t *testing.T) {
	repo, ids := ambiguousRepo(t, true)
	for name, text := range map[string]string{"lower": "d0bc", "upper": "D0BC"} {
		t.Run(name, func(t *testing.T) {
			m := newShaMoves(t, repo)
			m.moves("first", ids[0], ids[0], false)
			m.warns("gated", text, ids[0], ambiguousWarning(text, ids[0]))
		})
	}
	t.Run("json", func(t *testing.T) {
		m := newShaMoves(t, repo)
		m.moves("first", ids[0], ids[0], false)
		out := m.warns("gated", "d0bc", ids[0], ambiguousWarning("d0bc", ids[0]), "--json")
		if !json.Valid([]byte(out)) {
			t.Errorf("stdout is not one JSON document: %q", out)
		}
	})
	t.Run("recorded commit missing", func(t *testing.T) {
		missing := "d0bc" + strings.Repeat("0", 36)
		m := newShaMoves(t, repo)
		m.moves("first", missing, missing, false)
		m.warns("gated", "d0bc", missing, ambiguousWarning("d0bc", missing))
	})
}

// A blob and a tag object are not commits, so neither makes the text ambiguous.
func TestMoveShaEdgeAmbiguousOtherObjects(t *testing.T) {
	repo, ids := ambiguousRepo(t, false)
	gitc(t, repo, "checkout", "-q", "--orphan", "other")
	other := emptyCommit(t, repo, "other")
	tag := "object " + other + "\ntype commit\ntag v\ntagger t <t@example.com> 1700000000 +0000\n\n"
	storeObject(t, repo, "blob", "")
	storeObject(t, repo, "tag", tag)
	t.Run("only the recorded commit fits", func(t *testing.T) {
		m := newShaMoves(t, repo)
		m.moves("first", ids[0], ids[0], false)
		m.warns("gated", "d0bc", ids[0], "")
	})
	t.Run("no commit fits", func(t *testing.T) {
		empty := t.TempDir()
		gitc(t, empty, "init", "-q", "--object-format=sha1", empty)
		storeObject(t, empty, "blob", "")
		// Two tags, or git would resolve the text to the commit one tag names.
		storeObject(t, empty, "tag", tag+"a")
		storeObject(t, empty, "tag", tag+"b")
		m := newShaMoves(t, empty)
		m.moves("first", ids[0], ids[0], false)
		m.warns("gated", "d0bc", ids[0], "")
	})
}

func TestMoveShaEdgeAmbiguousRefused(t *testing.T) {
	repo, ids := ambiguousRepo(t, true)
	first := "cafe" + strings.Repeat("0", 36)
	m := newShaMoves(t, repo)
	m.moves("first", first, first, false)
	m.moves("second", ids[0], ids[0], false)
	code, _, errOut := runIn(m.a, "task", "move", m.task.Short, "gated", "--sha", "d0bc")
	if code != 1 || !strings.Contains(errOut, "is not the sha recorded entering first") || strings.Contains(errOut, "warning") {
		t.Errorf("exit %d %q, want a shaIs refusal and no warning", code, errOut)
	}
	if got, err := m.st.Task(ctx, m.task.ID); err != nil || got.State != "second" || got.Shas["gated"] != "" {
		t.Errorf("task %+v, %v; want nothing recorded", got, err)
	}
}

// The check fails while git still resolves the text to no commit.
func TestMoveShaEdgeAmbiguousCheckFails(t *testing.T) {
	check := commitsWithPrefix
	t.Cleanup(func() { commitsWithPrefix = check })
	commitsWithPrefix = func(git.Repo, context.Context, string) ([]string, error) {
		return nil, errors.New("boom")
	}
	repo, ids := ambiguousRepo(t, true)
	m := newShaMoves(t, repo)
	m.moves("first", ids[0], ids[0], false)
	m.warns("gated", "d0bc", ids[0], fmt.Sprintf("rig task move: warning: --sha \"d0bc\" may fit more than one commit (boom); recorded as %s, the one already recorded on the task\n", ids[0]))
}
