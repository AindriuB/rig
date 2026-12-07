package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/gitref"
)

type evEnv struct {
	t    *testing.T
	repo string
	st   store.Store
}

func newEventsEnv(t *testing.T) *evEnv {
	t.Helper()
	repo, _ := newRepo(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	st, err := gitref.Open(git.Repo{Dir: repo}, store.Options{Actor: "tester", Now: tick()})
	if err != nil {
		t.Fatal(err)
	}
	return &evEnv{t: t, repo: repo, st: st}
}

func (e *evEnv) app(out, errOut *bytes.Buffer) *app {
	a := &app{stdout: out, stderr: errOut, cwd: e.repo, now: tick(),
		getenv: func(k string) string {
			if k == "RIG_WORKFLOW" {
				return "basic"
			}
			return ""
		}}
	a.store = a.openStore
	return a
}

func (e *evEnv) events(args ...string) result {
	e.t.Helper()
	var out, errOut bytes.Buffer
	code := e.app(&out, &errOut).run(ctx, append([]string{"events"}, args...))
	return result{code, out.String(), errOut.String()}
}

func (e *evEnv) newTask(slug string) store.Task {
	e.t.Helper()
	tk, err := e.st.CreateTask(ctx, store.NewTask{Slug: slug, Initial: "open"})
	if err != nil {
		e.t.Fatal(err)
	}
	return tk
}

func (e *evEnv) transition(ref, from, to string) {
	e.t.Helper()
	_, err := e.st.Update(ctx, ref, func(store.Task, []store.Finding) ([]store.Event, error) {
		ev, err := store.NewEvent(store.KindTransition, store.TransitionData{From: from, To: to})
		return []store.Event{ev}, err
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

type evLine struct {
	Format int            `json:"format"`
	Event  store.Event    `json:"event"`
	Task   map[string]any `json:"task"`
}

func evLines(t *testing.T, out string) []evLine {
	t.Helper()
	var ls []evLine
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l == "" {
			continue
		}
		var x evLine
		if err := json.Unmarshal([]byte(l), &x); err != nil {
			t.Fatalf("bad line %q: %v", l, err)
		}
		ls = append(ls, x)
	}
	return ls
}

func TestEventsFromStart(t *testing.T) {
	e := newEventsEnv(t)
	for _, s := range []string{"a", "b", "c"} {
		e.newTask(s)
	}
	e.transition("a", "open", "active")
	if _, err := e.st.AddNote(ctx, store.Note{Kind: "n", Text: "repo note"}); err != nil {
		t.Fatal(err)
	}
	r := e.events("--from-start", "--json")
	if r.code != 0 || r.errOut != "" {
		t.Fatalf("%+v", r)
	}
	ls := evLines(t, r.out)
	if len(ls) != 5 {
		t.Fatalf("got %d lines: %s", len(ls), r.out)
	}
	last := map[string]int{}
	nulls := 0
	for _, l := range ls {
		if l.Format != 1 {
			t.Errorf("format %d", l.Format)
		}
		if l.Task == nil {
			nulls++
			continue
		}
		id := l.Task["id"].(string)
		if l.Event.Seq <= last[id] {
			t.Errorf("task %s out of order at seq %d", id, l.Event.Seq)
		}
		last[id] = l.Event.Seq
	}
	if nulls != 1 {
		t.Errorf("%d null tasks, want 1", nulls)
	}
}

// AC1, AC2: plain rig events prints the last 20 in global time order and writes nothing.
func TestEventsPlainPrintsRecent(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	e.newTask("b")
	for i := 0; i < 11; i++ {
		e.transition("a", "x", "y")
		e.transition("b", "x", "y")
	}
	if _, err := e.st.AddNote(ctx, store.Note{Kind: "n", Text: "repo note"}); err != nil {
		t.Fatal(err)
	}
	all := e.events("--from-start", "--json")
	want := strings.Split(strings.TrimSpace(all.out), "\n")
	if len(want) != 25 {
		t.Fatalf("%d events", len(want))
	}
	before := e.fileSnapshot()
	r := e.events("--json")
	if r.code != 0 || r.out != strings.Join(want[5:], "\n")+"\n" {
		t.Fatalf("%+v", r)
	}
	if after := e.fileSnapshot(); after != before {
		t.Errorf("plain events changed files:\nbefore %s\nafter  %s", before, after)
	}
}

// fileSnapshot lists every file under <common>/rig with its size and mtime,
// plus the worktree status.
func (e *evEnv) fileSnapshot() string {
	e.t.Helper()
	var b strings.Builder
	root := filepath.Join(e.repo, ".git", "rig")
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		b.WriteString(p + " " + strconv.FormatInt(fi.Size(), 10) + " " + fi.ModTime().String() + "\n")
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	out, err := exec.CommandContext(context.Background(), "git", "-C", e.repo, "status", "--porcelain", "--ignored").Output()
	if err != nil {
		e.t.Fatal(err)
	}
	return b.String() + string(out)
}

func TestEventsPlainFewer(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	e.transition("a", "open", "active")
	e.transition("a", "active", "done")
	if r := e.events("--json"); r.code != 0 || len(evLines(t, r.out)) != 3 {
		t.Fatalf("%+v", r)
	}
}

// AC3: --from-start without a cursor interleaves tasks in time order.
func TestEventsFromStartTimeOrder(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	e.newTask("b")
	e.transition("a", "open", "active")
	e.transition("b", "open", "active")
	ls := evLines(t, e.events("--from-start", "--json").out)
	if len(ls) != 4 {
		t.Fatalf("%d lines", len(ls))
	}
	for i := 1; i < len(ls); i++ {
		if ls[i].Event.Time.Before(ls[i-1].Event.Time) {
			t.Errorf("line %d is earlier than line %d", i, i-1)
		}
	}
	if ls[0].Task["slug"] == ls[1].Task["slug"] {
		t.Errorf("tasks not interleaved: %v %v", ls[0].Task["slug"], ls[1].Task["slug"])
	}
}

// AC4: a named cursor is saved under the common dir and resumed.
func TestEventsNamedCursorResumes(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	if r := e.events("--cursor", "w", "--from-start"); r.code != 0 || strings.Count(r.out, "\n") != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(e.repo, ".git", "rig", "cursors", "w")); err != nil {
		t.Fatalf("cursor not saved: %v", err)
	}
	e.transition("a", "open", "active")
	e.transition("a", "active", "done")
	if r := e.events("--cursor", "w", "--json"); r.code != 0 || len(evLines(t, r.out)) != 2 {
		t.Fatalf("second: %+v", r)
	}
	if r := e.events("--cursor", "w", "--json"); r.code != 0 || r.out != "" {
		t.Fatalf("third: %+v", r)
	}
}

// AC5: two names advance independently.
func TestEventsNamedCursorsIndependent(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	e.events("--cursor", "w1", "--from-start")
	e.events("--cursor", "w2", "--from-start")
	e.transition("a", "open", "active")
	if r := e.events("--cursor", "w1", "--json"); len(evLines(t, r.out)) != 1 {
		t.Fatalf("w1: %+v", r)
	}
	if r := e.events("--cursor", "w2", "--json"); len(evLines(t, r.out)) != 1 {
		t.Fatalf("w2 lost its events: %+v", r)
	}
}

// AC6: all worktrees of a repository share a named cursor.
func TestEventsNamedCursorSharedByWorktrees(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	wt := filepath.Join(filepath.Dir(e.repo), "wt")
	gitc(t, e.repo, "worktree", "add", "-q", "-b", "other", wt)
	e.events("--cursor", "w", "--from-start")
	e.transition("a", "open", "active")
	var out, errOut bytes.Buffer
	a := e.app(&out, &errOut)
	a.cwd = wt
	if code := a.run(ctx, []string{"events", "--cursor", "w", "--json"}); code != 0 || len(evLines(t, out.String())) != 1 {
		t.Fatalf("%d %s %s", code, out.String(), errOut.String())
	}
}

// AC9: --follow with no cursor flag starts at the current tips.
func TestEventsFollowStartsAtTips(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	f := &countFeeder{Store: e.st}
	var out, errOut bytes.Buffer
	a := e.app(&out, &errOut)
	a.store = func(context.Context, string) (store.Store, error) { return f, nil }
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- a.run(cctx, []string{"events", "--follow"}) }()
	deadline := time.Now().Add(5 * time.Second)
	for f.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if out.Len() != 0 {
		t.Errorf("printed old events: %q", out.String())
	}
}

func TestEventsCursorFileResumes(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	c := filepath.Join(t.TempDir(), "c")
	if r := e.events("--cursor-file", c, "--from-start"); r.code != 0 || strings.Count(r.out, "\n") != 1 {
		t.Fatalf("%+v", r)
	}
	e.transition("a", "open", "active")
	e.transition("a", "active", "done")
	e.newTask("b")
	before, _ := os.ReadFile(c)

	r := e.events("--since", c, "--json")
	if r.code != 0 || len(evLines(t, r.out)) != 3 {
		t.Fatalf("--since: %+v", r)
	}
	if after, _ := os.ReadFile(c); !bytes.Equal(before, after) {
		t.Fatalf("--since changed the cursor file")
	}
	r2 := e.events("--cursor-file", c, "--json")
	if r2.code != 0 || r2.out != r.out {
		t.Fatalf("--cursor-file differs from --since:\n%s\n%s", r2.out, r.out)
	}
	if r := e.events("--cursor-file", c, "--json"); r.code != 0 || r.out != "" {
		t.Fatalf("third run: %+v", r)
	}
}

func TestEventsCursorFileMissingDirFails(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	dir := filepath.Join(t.TempDir(), "missing")
	c := filepath.Join(dir, "deeper", "c")
	if r := e.events("--cursor-file", c, "--from-start"); r.code != 2 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatalf("--cursor-file created %s", dir)
	}
}

func TestEventsDelayedTransitionState(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	e.transition("a", "open", "pr_open")
	e.transition("a", "pr_open", "merged")
	r := e.events("--from-start", "--json")
	found := false
	for _, l := range evLines(t, r.out) {
		if l.Event.Kind != store.KindTransition {
			continue
		}
		var d store.TransitionData
		_ = json.Unmarshal(l.Event.Data, &d)
		if d.To != "pr_open" {
			continue
		}
		found = true
		if l.Task["state"] != "pr_open" || l.Task["recordedState"] != "pr_open" {
			t.Errorf("task = %v", l.Task)
		}
		if _, has := l.Task["headSha"]; has {
			t.Errorf("headSha present")
		}
	}
	if !found {
		t.Fatalf("no transition into pr_open: %s", r.out)
	}
}

func TestEventsHeldLog(t *testing.T) {
	e := newEventsEnv(t)
	bad := e.newTask("bad")
	e.newTask("good")
	c := filepath.Join(t.TempDir(), "c")
	if r := e.events("--cursor-file", c, "--from-start"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	before, _ := os.ReadFile(c)
	e.transition("good", "open", "active")
	// Append an unreadable line to bad's log, with an event after it.
	g := git.Repo{Dir: e.repo}
	ref := gitref.TasksPrefix + bad.ID
	tip, _, _ := g.ResolveRef(ctx, ref)
	blobs, _ := g.ReadBlobs(ctx, []string{tip + ":" + gitref.LogFile})
	data := append(append([]byte{}, blobs[0].Data...), "not json\n"...)
	data = append(data, blobs[0].Data...)
	blob, _ := g.WriteBlob(ctx, data)
	tree, _ := g.MakeTree(ctx, []git.TreeEntry{{Mode: "100644", Type: "blob", OID: blob, Name: gitref.LogFile}})
	commit, err := g.CommitTree(ctx, tree, []string{tip}, "garbage")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.UpdateRef(ctx, ref, commit, tip); err != nil {
		t.Fatal(err)
	}
	r := e.events("--cursor-file", c, "--json")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	ls := evLines(t, r.out)
	if len(ls) != 1 || ls[0].Task["slug"] != "good" {
		t.Fatalf("lines: %s", r.out)
	}
	if !strings.Contains(r.errOut, "bad") || !strings.Contains(r.errOut, "1") {
		t.Errorf("stderr %q does not name the task and count", r.errOut)
	}
	var cur struct {
		Logs map[string]struct{ Tip string }
	}
	raw, _ := os.ReadFile(c)
	_ = json.Unmarshal(raw, &cur)
	var old struct {
		Logs map[string]struct{ Tip string }
	}
	_ = json.Unmarshal(before, &old)
	if cur.Logs[ref].Tip != old.Logs[ref].Tip {
		t.Errorf("held task's cursor entry moved")
	}
}

func TestEventsFollow(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	c := filepath.Join(t.TempDir(), "c")
	pr, pw := newPipe()
	var errOut bytes.Buffer
	a := e.app(nil, &errOut)
	a.stdout = pw
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan int, 1)
	go func() {
		done <- a.run(cctx, []string{"events", "--follow", "--cursor-file", c, "--json"})
		_ = pw.Close()
	}()
	// Let the first scan record the baseline, then write.
	time.Sleep(300 * time.Millisecond)
	e.transition("a", "open", "active")
	lines := make(chan string, 1)
	go func() {
		s := bufio.NewScanner(pr)
		if s.Scan() {
			lines <- s.Text()
		}
	}()
	select {
	case l := <-lines:
		if !strings.Contains(l, `"kind":"transition"`) {
			t.Fatalf("line %s", l)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event within 3s")
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d, stderr %q", code, errOut.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not stop")
	}
	if r := e.events("--since", c, "--json"); r.code != 0 || r.out != "" {
		t.Fatalf("cursor does not cover the event: %+v", r)
	}
}

// TestEventsFollowHelper is not a test: with RIG_EVENTS_HELPER set it runs
// `rig events --follow` through the real main, which exits with its code.
func TestEventsFollowHelper(t *testing.T) {
	repo := os.Getenv("RIG_EVENTS_HELPER")
	if repo == "" {
		t.Skip("helper for TestEventsFollowSIGTERM")
	}
	t.Chdir(repo)
	t.Setenv("RIG_WORKFLOW", "basic")
	os.Args = []string{"rig", "events", "--follow", "--cursor-file", os.Getenv("RIG_EVENTS_CURSOR"), "--json"}
	main()
}

// AC8: a real SIGTERM ends --follow with exit 0 and the cursor covers what
// was printed.
func TestEventsFollowSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signals")
	}
	e := newEventsEnv(t)
	e.newTask("a")
	c := filepath.Join(t.TempDir(), "c")
	cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestEventsFollowHelper$")
	cmd.Env = append(os.Environ(), "RIG_EVENTS_HELPER="+e.repo, "RIG_EVENTS_CURSOR="+c)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	lines := make(chan string, 16)
	go func() {
		s := bufio.NewScanner(out)
		for s.Scan() {
			lines <- s.Text()
		}
		close(lines)
	}()
	// Child start-up time varies, so keep adding tasks until one shows up
	// after the child's baseline scan.
	var first string
	deadline := time.After(20 * time.Second)
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for n := 0; first == ""; {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("child ended early: %q", errOut.String())
			}
			first = l
		case <-tick.C:
			n++
			e.newTask("t" + strconv.Itoa(n))
		case <-deadline:
			t.Fatalf("no event from child; stderr %q", errOut.String())
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waited = true
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child did not exit 0: %v; stderr %q", err, errOut.String())
	}
	r := e.events("--since", c, "--json")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(c); err != nil {
		t.Fatalf("cursor file not written: %v", err)
	}
	for _, l := range strings.Split(r.out, "\n") {
		if l == first {
			t.Fatalf("cursor does not cover printed event %s", first)
		}
	}
}

func TestEventsUsageErrors(t *testing.T) {
	e := newEventsEnv(t)
	if r := e.events("--since", "a", "--cursor-file", "b"); r.code != 2 {
		t.Errorf("both: %+v", r)
	}
	if r := e.events("extra"); r.code != 2 {
		t.Errorf("positional: %+v", r)
	}
}

func newPipe() (*os.File, *os.File) {
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	return r, w
}

// scriptFeeder wraps a store and answers Feed from a script of held lists.
type scriptFeeder struct {
	store.Store
	held  [][]store.HeldLog
	calls atomic.Int32
}

func (f *scriptFeeder) Feed(_ context.Context, _ *store.Cursor) (store.FeedResult, error) {
	i := min(int(f.calls.Add(1))-1, len(f.held)-1)
	return store.FeedResult{Next: store.NewCursor(), Held: f.held[i]}, nil
}

func TestEventsHeldWarnsOncePerChange(t *testing.T) {
	e := newEventsEnv(t)
	h := []store.HeldLog{{Name: "bad", Skipped: 2}}
	f := &scriptFeeder{Store: e.st, held: [][]store.HeldLog{h, h, h, nil}}
	var out, errOut bytes.Buffer
	a := e.app(&out, &errOut)
	a.store = func(context.Context, string) (store.Store, error) { return f, nil }
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- a.run(cctx, []string{"events", "--follow"}) }()
	deadline := time.Now().Add(5 * time.Second)
	for f.calls.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if f.calls.Load() < 4 {
		t.Fatalf("only %d scans", f.calls.Load())
	}
	s := errOut.String()
	if n := strings.Count(s, "bad held: 2 unreadable"); n != 1 {
		t.Errorf("held line printed %d times: %q", n, s)
	}
	if n := strings.Count(s, "bad no longer held"); n != 1 {
		t.Errorf("release line printed %d times: %q", n, s)
	}
}

func TestEventsOneShotHeldOnce(t *testing.T) {
	e := newEventsEnv(t)
	f := &scriptFeeder{Store: e.st, held: [][]store.HeldLog{{{Name: "bad", Skipped: 1}}}}
	var out, errOut bytes.Buffer
	a := e.app(&out, &errOut)
	a.store = func(context.Context, string) (store.Store, error) { return f, nil }
	if code := a.run(ctx, []string{"events"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if n := strings.Count(errOut.String(), "bad held: 1 unreadable"); n != 1 {
		t.Errorf("held line printed %d times: %q", n, errOut.String())
	}
}

// countFeeder delegates Feed to the real store and counts the scans.
type countFeeder struct {
	store.Store
	calls atomic.Int32
}

func (f *countFeeder) Feed(ctx context.Context, cur *store.Cursor) (store.FeedResult, error) {
	f.calls.Add(1)
	return f.Store.(store.Feeder).Feed(ctx, cur)
}

// AC7: a baseline over a still-unreadable log stays held on the next scan.
func TestEventsFollowBaselineHeldStaysHeld(t *testing.T) {
	e := newEventsEnv(t)
	bad := e.newTask("bad")
	g := git.Repo{Dir: e.repo}
	ref := gitref.TasksPrefix + bad.ID
	tip, _, _ := g.ResolveRef(ctx, ref)
	blobs, _ := g.ReadBlobs(ctx, []string{tip + ":" + gitref.LogFile})
	blob, _ := g.WriteBlob(ctx, append(append([]byte{}, blobs[0].Data...), "not json\n"...))
	tree, _ := g.MakeTree(ctx, []git.TreeEntry{{Mode: "100644", Type: "blob", OID: blob, Name: gitref.LogFile}})
	commit, err := g.CommitTree(ctx, tree, []string{tip}, "garbage")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.UpdateRef(ctx, ref, commit, tip); err != nil {
		t.Fatal(err)
	}
	f := &countFeeder{Store: e.st}
	var out, errOut bytes.Buffer
	a := e.app(&out, &errOut)
	a.store = func(context.Context, string) (store.Store, error) { return f, nil }
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- a.run(cctx, []string{"events", "--follow"}) }()
	deadline := time.Now().Add(5 * time.Second)
	for f.calls.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if f.calls.Load() < 3 {
		t.Fatalf("only %d scans", f.calls.Load())
	}
	s := errOut.String()
	if n := strings.Count(s, "bad held: 1 unreadable"); n != 1 {
		t.Errorf("held line printed %d times: %q", n, s)
	}
	if strings.Contains(s, "no longer held") {
		t.Errorf("released while still unreadable: %q", s)
	}
}

// errCode decodes the one --json error document in out.
func errCode(t *testing.T, out string) string {
	t.Helper()
	var doc struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout %q is not one document: %v", out, err)
	}
	return doc.Error.Code
}

// noCursors fails if the named-cursor folder exists.
func (e *evEnv) noCursors() {
	e.t.Helper()
	if _, err := os.Stat(filepath.Join(e.repo, ".git", "rig", "cursors")); err == nil {
		e.t.Errorf("cursors folder exists")
	}
}

// AC7: any two cursor flags are a usage error that writes nothing.
func TestEventsCursorFlagsExclusive(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	c := filepath.Join(t.TempDir(), "c")
	for _, args := range [][]string{
		{"--cursor", "w", "--cursor-file", c},
		{"--cursor", "w", "--since", c},
		{"--cursor-file", c, "--since", c},
		{"--cursor", "w", "--cursor-file", c, "--since", c},
	} {
		r := e.events(append(args, "--json", "--from-start")...)
		if r.code != 2 || errCode(t, r.out) != "usage" {
			t.Errorf("%v: %+v", args, r)
		}
		if _, err := os.Stat(c); err == nil {
			t.Errorf("%v: wrote the cursor file", args)
		}
	}
	e.noCursors()
}

// AC8: a bad cursor name is a usage error and creates nothing.
func TestEventsCursorBadName(t *testing.T) {
	e := newEventsEnv(t)
	e.newTask("a")
	for _, name := range []string{"../x", "A", "a/b", strings.Repeat("a", 41)} {
		r := e.events("--cursor", name, "--json", "--from-start")
		if r.code != 2 || errCode(t, r.out) != "usage" {
			t.Errorf("%q: %+v", name, r)
		}
	}
	if r := e.events("--cursor=-x", "--json", "--from-start"); r.code != 2 || errCode(t, r.out) != "usage" {
		t.Errorf("-x: %+v", r)
	}
	e.noCursors()
	// A well-formed name is accepted.
	if r := e.events("--cursor", "ok-1", "--json"); r.code != 0 {
		t.Errorf("valid name: %+v", r)
	}
}
