package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/gitref"
	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/tracker/trackertest"
)

func TestOpenStore(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	repo, _ := newRepo(t)
	fixed := time.Date(2026, 11, 22, 10, 4, 5, 0, time.UTC)
	newTask := store.NewTask{Slug: "s", Initial: "todo"}

	for _, tc := range []struct {
		env       map[string]string
		userName  string
		wantActor string
	}{
		{map[string]string{"RIG_ACTOR": "agent-7"}, "Ada", "agent-7"},
		{nil, "Ada", "Ada"},
		{nil, "", "unknown"},
	} {
		if tc.userName != "" {
			gitc(t, repo, "config", "user.name", tc.userName)
		} else {
			gitc(t, repo, "config", "--unset", "user.name")
		}
		a := &app{getenv: func(k string) string { return tc.env[k] }, now: func() time.Time { return fixed }}
		s, err := a.openStore(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		task, err := s.CreateTask(ctx, newTask)
		if err != nil {
			t.Fatal(err)
		}
		evs, err := s.Events(ctx, task.ID)
		if err != nil || evs[0].Actor != tc.wantActor || !evs[0].Time.Equal(fixed) {
			t.Fatalf("actor %q time %v, want %q; err %v", evs[0].Actor, evs[0].Time, tc.wantActor, err)
		}
	}

	a := &app{getenv: func(string) string { return "" }, now: time.Now}
	if _, err := a.openStore(ctx, t.TempDir()); err == nil {
		t.Fatal("openStore outside a repository succeeded")
	}
}

// TestHelpListsPhase2Commands: `rig help` lists every phase-2 command, so a
// command cannot drop out of the usage text unnoticed.
func TestHelpListsPhase2Commands(t *testing.T) {
	r := rig(t, t.TempDir(), nil, nil, "help")
	for _, cmd := range []string{"task", "finding", "note", "workflow", "next", "context"} {
		if !strings.Contains(r.out, "rig "+cmd+" ") {
			t.Errorf("usage does not list rig %s", cmd)
		}
	}
}

// TestHelpUsageShowsFormatFlags: the commands that take --format name it, and
// --markdown, in their usage entry (the command line and its continuation lines).
func TestHelpUsageShowsFormatFlags(t *testing.T) {
	r := rig(t, t.TempDir(), nil, nil, "help", "--all")
	for _, prefix := range []string{"  rig task show ", "  rig task list ", "  rig context "} {
		var entry []string
		in := false
		for _, l := range strings.Split(r.out, "\n") {
			switch {
			case strings.HasPrefix(l, prefix):
				in = true
				entry = append(entry, l)
			case in && strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "  rig "):
				entry = append(entry, l)
			default:
				in = false
			}
		}
		text := strings.Join(entry, "\n")
		if !strings.Contains(text, "--format <text|json|markdown>") || !strings.Contains(text, "--markdown") {
			t.Errorf("usage entry %q lacks --format and --markdown: %q", prefix, text)
		}
	}
}

const strayRef = gitref.TasksPrefix + "01ZZZZZZZZZZZZZZZZZZZZZZZZ"

// command runs args on a copy of the app, as one rig process is one app.
func (e *trkEnv) command(args ...string) int {
	e.t.Helper()
	next := *e.a
	e.a = &next
	return e.run(args...)
}

// runOK runs args and fails unless rig exits 0.
func (e *trkEnv) runOK(args ...string) string {
	e.t.Helper()
	if code := e.command(args...); code != 0 {
		e.t.Fatalf("rig %v: exit %d: %s", args, code, e.err.String())
	}
	return e.out.String()
}

// damageCreated rewrites a task's created line so this rig cannot read it,
// and returns the ref and its new object id.
func (e *trkEnv) damageCreated(id, old, repl string) (ref, oid string) {
	e.t.Helper()
	ref = gitref.TasksPrefix + id
	log := gitc(e.t, e.repo, "cat-file", "blob", ref+":"+gitref.LogFile)
	first, rest, _ := strings.Cut(log, "\n")
	broken := strings.Replace(first, old, repl, 1)
	if broken == first {
		e.t.Fatalf("no %q in %s", old, first)
	}
	return ref, e.setLog(ref, broken+"\n"+rest+"\n")
}

// setLog commits log as ref's log.jsonl and returns the ref's new object id.
func (e *trkEnv) setLog(ref, log string) string {
	e.t.Helper()
	repo := git.Repo{Dir: e.repo}
	blob, err := repo.WriteBlob(ctx, []byte(log))
	if err != nil {
		e.t.Fatal(err)
	}
	tree, err := repo.MakeTree(ctx, []git.TreeEntry{{Mode: "100644", Type: "blob", OID: blob, Name: gitref.LogFile}})
	if err != nil {
		e.t.Fatal(err)
	}
	tip := gitc(e.t, e.repo, "rev-parse", ref)
	oid, err := repo.CommitTree(ctx, tree, []string{tip}, "damage\n")
	if err != nil {
		e.t.Fatal(err)
	}
	if err := repo.UpdateRef(ctx, ref, oid, tip); err != nil {
		e.t.Fatal(err)
	}
	return oid
}

func (e *trkEnv) reportedOnce(ref string) {
	e.t.Helper()
	got := e.err.String()
	if strings.Count(got, ref) != 1 || !strings.Contains(got, "cannot be read") {
		e.t.Fatalf("stderr does not name %s once: %q", ref, got)
	}
}

var otherReads = [][]string{
	{"task", "list"}, {"task", "list", "--json"}, {"task", "show", "other"},
	{"finding", "list", "other"}, {"note", "list", "other"}, {"note", "list"},
}

// readsAndWritesUnaffected compares the reads of the healthy tasks with what
// they gave before the damage, and writes to them.
func (e *trkEnv) readsAndWritesUnaffected(ref string, want []string) {
	e.t.Helper()
	for i, args := range otherReads {
		if got := e.runOK(args...); got != want[i] {
			e.t.Fatalf("rig %v: stdout %q, want %q", args, got, want[i])
		}
		e.reportedOnce(ref)
	}
	for _, args := range [][]string{
		{"task", "new", "--slug", "later", "--title", "Later"},
		{"task", "move", "other", "active"},
		{"note", "add", "other", "--kind", "history", "--text", "more"},
	} {
		e.runOK(args...)
	}
}

func (e *trkEnv) reads() (out []string) {
	e.t.Helper()
	for _, args := range otherReads {
		out = append(out, e.runOK(args...))
	}
	return out
}

func TestAuditB1RefWithNoLogFile(t *testing.T) {
	e := newTrkEnv(t, nil)
	e.mkTask("other")
	e.runOK("note", "add", "other", "--kind", "history", "--text", "kept")
	want := e.reads()
	oid := gitc(t, e.repo, "rev-parse", "HEAD")
	gitc(t, e.repo, "update-ref", strayRef, oid)

	e.readsAndWritesUnaffected(strayRef, want)
	if code := e.command("task", "show", strings.TrimPrefix(strayRef, gitref.TasksPrefix)); code != 2 ||
		!strings.Contains(e.err.String(), strayRef+" cannot be read") || strings.Contains(e.err.String(), "not found") {
		t.Fatalf("show damaged: exit %d, stderr %q", code, e.err.String())
	}
	if got := gitc(t, e.repo, "rev-parse", strayRef); got != oid {
		t.Fatalf("damaged ref moved: %s", got)
	}
}

func TestAuditB3UnreadableCreatedLine(t *testing.T) {
	for name, edit := range map[string][2]string{
		"does not parse": {"{", "{broken "},
		"unknown v":      {`"v":1,`, `"v":9,`},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTrkEnv(t, ghCfg())
			e.tr = trackertest.New(allCaps, []tracker.Issue{issue("12", "Twelve"), issue("13", "Thirteen")}, nil)
			e.mkTask("other")
			want := e.reads()
			var v struct {
				ID string `json:"id"`
			}
			if code := e.json(&v, "task", "new", "--from", "github:12"); code != 0 {
				t.Fatalf("exit %d: %s", code, e.err.String())
			}
			ref, oid := e.damageCreated(v.ID, edit[0], edit[1])

			e.readsAndWritesUnaffected(ref, want)
			if code := e.command("task", "show", v.ID); code != 2 ||
				!strings.Contains(e.err.String(), ref+" cannot be read") || strings.Contains(e.err.String(), "not found") {
				t.Fatalf("show damaged: exit %d, stderr %q", code, e.err.String())
			}

			before := gitc(t, e.repo, "for-each-ref", "refs/rig/")
			for _, args := range [][]string{
				{"task", "new", "--from", "github:12"}, {"tracker", "pull", "12"}, {"task", "link", "other", "12"},
			} {
				if code := e.command(args...); code != 2 || !strings.Contains(e.err.String(), ref) {
					t.Fatalf("rig %v: exit %d, stderr %q", args, code, e.err.String())
				}
				if got := gitc(t, e.repo, "for-each-ref", "refs/rig/"); got != before {
					t.Fatalf("rig %v wrote:\n%s", args, got)
				}
			}
			e.runOK("task", "new", "--from", "github:13")
			e.runOK("tracker", "pull", "13")
			// 13 is now linked; unlink it so the link command has work to do.
			e.runOK("task", "unlink", "13")
			e.runOK("task", "link", "other", "13")
			if got := gitc(t, e.repo, "rev-parse", ref); got != oid {
				t.Fatalf("damaged ref moved: %s", got)
			}
		})
	}
}

// strayEnv has one task, "other", and one damaged ref.
func strayEnv(t *testing.T) *trkEnv {
	t.Helper()
	e := newTrkEnv(t, nil)
	e.mkTask("other")
	gitc(t, e.repo, "update-ref", strayRef, gitc(t, e.repo, "rev-parse", "HEAD"))
	return e
}

// A command that reads the store only through Feed still names the damaged ref.
func TestAuditB1FeedCommandNamesDamagedRef(t *testing.T) {
	e := strayEnv(t)
	e.runOK("events")
	e.reportedOnce(strayRef)
}

// A command that reads the store several times names the damaged ref once.
func TestAuditB1WriteNamesDamagedRefOnce(t *testing.T) {
	e := strayEnv(t)
	e.runOK("task", "move", "other", "active")
	e.reportedOnce(strayRef)
}

// linkCommands link issue 12, unlinking it between, so each has work to do.
func (e *trkEnv) linkCommands(ref string, refused bool) {
	e.t.Helper()
	for _, args := range [][]string{
		{"task", "new", "--from", "github:12"}, {"tracker", "pull", "12"}, {"task", "link", "other", "12"},
	} {
		if !refused {
			e.runOK(args...)
			e.runOK("task", "unlink", "12")
			continue
		}
		before := gitc(e.t, e.repo, "for-each-ref", "refs/rig/")
		if code := e.command(args...); code != 2 || !strings.Contains(e.err.String(), ref+" cannot be read and holds a link") {
			e.t.Fatalf("rig %v: exit %d, stderr %q", args, code, e.err.String())
		}
		if got := gitc(e.t, e.repo, "for-each-ref", "refs/rig/"); got != before {
			e.t.Fatalf("rig %v wrote:\n%s", args, got)
		}
	}
}

// A damaged log stops a link to its own issue only, not to the same number in
// another project or on another host.
func TestAuditB3DamagedLinkComparesProjectAndHost(t *testing.T) {
	for name, tc := range map[string]struct {
		old, repl string
		refused   bool
	}{
		"another project": {`"project":"acme/rig"`, `"project":"acme/other"`, false},
		"another host":    {`"host":"github.com"`, `"host":"git.example"`, false},
		"same project":    {`"project":"acme/rig"`, `"project":"Acme/Rig"`, true},
		"no project":      {`"project":"acme/rig",`, ``, true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTrkEnv(t, ghCfg())
			e.tr = trackertest.New(allCaps, []tracker.Issue{issue("12", "Twelve")}, nil)
			e.mkTask("other")
			var v struct {
				ID string `json:"id"`
			}
			if code := e.json(&v, "task", "new", "--from", "github:12"); code != 0 {
				t.Fatalf("exit %d: %s", code, e.err.String())
			}
			e.damageCreated(v.ID, tc.old, tc.repl)
			ref, _ := e.damageCreated(v.ID, `"v":1,`, `"v":9,`)
			e.linkCommands(ref, tc.refused)
		})
	}
}

// Push creates the issue before it links it, so a damaged log that holds the
// new number in another project must not stop the link.
func TestAuditB3PushPastSameNumberInAnotherProject(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	held := e.task("held", "")
	e.runOK("tracker", "push", held)
	key := e.linkOf(held).Key
	ref := gitref.TasksPrefix + e.ids["held"]
	log := gitc(t, e.repo, "cat-file", "blob", ref+":"+gitref.LogFile)
	log = strings.ReplaceAll(log, `"project":"acme/rig"`, `"project":"acme/other"`)
	e.setLog(ref, "{broken "+log+"\n")

	e.fk = trackertest.New(pushCaps, nil, nil)
	e.fk.Types = pushTypes
	e.tr = e.fk
	other := e.task("fresh", "")
	e.runOK("tracker", "push", other)
	if x := e.linkOf(other); x == nil || x.Key != key {
		t.Fatalf("link %+v, want %s", x, key)
	}
	var out pushJSON
	if code := e.json(&out, "tracker", "push", other); code != 0 {
		t.Fatalf("second push: exit %d: %s", code, e.err.String())
	}
	if len(out.Pushed) != 0 || len(out.Skipped) != 1 || out.Skipped[0].Key != key || len(e.fk.Created) != 1 {
		t.Fatalf("second push %+v, created %d", out, len(e.fk.Created))
	}
}

// A report record names no project, so it does not stop a push past the same
// number in another project.
func TestAuditB3PushPastReportedIssueOfAnotherProject(t *testing.T) {
	e := newPushEnv(t, pushCaps)
	held := e.task("held", "")
	e.runOK("tracker", "push", held)
	key := e.linkOf(held).Key
	ref := gitref.TasksPrefix + e.ids["held"]
	log := gitc(t, e.repo, "cat-file", "blob", ref+":"+gitref.LogFile)
	log = strings.ReplaceAll(log, `"project":"acme/rig"`, `"project":"acme/other"`)
	report := `{"v":1,"kind":"tracker.report","data":{"kind":"github","key":"` + key + `"}}`
	e.setLog(ref, "{broken "+log+"\n"+report+"\n")

	e.fk = trackertest.New(pushCaps, nil, nil)
	e.fk.Types = pushTypes
	e.tr = e.fk
	other := e.task("fresh", "")
	e.runOK("tracker", "push", other)
	if x := e.linkOf(other); x == nil || x.Key != key {
		t.Fatalf("link %+v, want %s", x, key)
	}
}
