package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/claim"
	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/hookstate"
	"github.com/AindriuB/rig/internal/proc"
	"github.com/AindriuB/rig/internal/selfupdate"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/gitref"
	"github.com/AindriuB/rig/internal/workflow"
)

// call is one run of a queued hook as the fake runner saw it.
type call struct {
	argv  []string
	env   map[string]string
	event string
	kind  string
	task  string // the payload's task id, "" for a repository note
	dir   string
}

// fakeRunner stands in for ProcRunner: fn decides each call's result.
type fakeRunner struct {
	mu    sync.Mutex
	dir   string
	calls []call
	fn    func(c call) error
}

func (f *fakeRunner) Run(context.Context, []string, []byte) error { panic("queued hooks use RunHook") }

func (f *fakeRunner) RunHook(_ context.Context, argv []string, stdin []byte, h workflow.HookRun) error {
	var p struct {
		Event store.Event
		Task  map[string]any
	}
	if err := json.Unmarshal(stdin, &p); err != nil {
		return err
	}
	c := call{argv: argv, env: map[string]string{}, event: p.Event.ID, kind: p.Event.Kind, dir: f.dir}
	for _, kv := range h.Env {
		k, v, _ := strings.Cut(kv, "=")
		c.env[k] = v
	}
	if p.Task != nil {
		c.task, _ = p.Task["id"].(string)
	}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(c)
	}
	return nil
}

func (f *fakeRunner) events() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, c.event)
	}
	return out
}

func (f *fakeRunner) reset() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

type deliverEnv struct {
	*hookEnv
	fake   *fakeRunner
	sleeps []time.Duration

	takeMu sync.Mutex
	q      *hookstate.Lease // the runner's lease on hook q, as last taken
	taken  bool
}

const queuedHook = `{"name":"q","mode":"queued","on":"kind:*","run":["hook-prog","{short}"]}`

// newDeliverEnv is a repository whose workflow has the given hooks, with
// the delivery runner and its sleep replaced by fakes.
func newDeliverEnv(t *testing.T, hooks string) *deliverEnv {
	t.Helper()
	e := &deliverEnv{hookEnv: newHookEnv(t, func(string, string) string { return hooks }), fake: &fakeRunner{}}
	oldRunner, oldSleep := deliverRunner, deliverSleep
	deliverRunner = func(dir string) workflow.Runner { e.fake.dir = dir; return e.fake }
	deliverSleep = func(ctx context.Context, d time.Duration) bool {
		e.sleeps = append(e.sleeps, d)
		return ctx.Err() == nil
	}
	oldLease, oldSave := onLease, afterCursorSave
	onLease = func(hook string, l *hookstate.Lease) {
		if hook == "q" {
			e.takeMu.Lock()
			e.q = l
			e.takeMu.Unlock()
		}
	}
	t.Cleanup(func() { deliverRunner, deliverSleep, onLease, afterCursorSave = oldRunner, oldSleep, oldLease, oldSave })
	return e
}

func (e *deliverEnv) deliver(ctx context.Context, args ...string) result {
	e.t.Helper()
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &errOut, cwd: e.repo, now: tick(),
		getenv: func(k string) string { return e.env[k] }}
	a.store = a.openStore
	code := a.run(ctx, append(append([]string{"hooks", "deliver"}, args...), "--repo", e.repo))
	return result{code, out.String(), errOut.String()}
}

func (e *deliverEnv) pass() result {
	e.t.Helper()
	r := e.deliver(context.Background())
	if r.code > 1 { // 1 is a pass that parked or skipped an event
		e.t.Fatalf("hooks deliver: %+v", r)
	}
	return r
}

func (e *deliverEnv) note(short string) {
	e.t.Helper()
	e.mustRig("note", "add", short, "--kind", "decision", "--text", "t")
}

func (e *deliverEnv) statePath() string {
	return hookstate.Path(filepath.Join(e.repo, ".git"), "hk", "q")
}

func (e *deliverEnv) ids(short string) []string {
	var ids []string
	for _, ev := range e.events(short) {
		ids = append(ids, ev.ID)
	}
	return ids
}

func eq(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

func fromStart(h string) string { return strings.Replace(h, `"mode"`, `"from":"start","mode"`, 1) }

// AC1
func TestDeliverOnePassOnce(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a, b := e.newTask("a"), e.newTask("b")
	e.note(a)
	e.note(a)
	e.note(b)
	e.pass()
	got := e.fake.events()
	if len(got) != 5 {
		t.Fatalf("%d deliveries, want 5: %v", len(got), got)
	}
	var onA []string
	inA := map[string]bool{}
	for _, id := range e.ids(a) {
		inA[id] = true
	}
	for _, id := range got {
		if inA[id] {
			onA = append(onA, id)
		}
	}
	if !eq(onA, e.ids(a)) {
		t.Fatalf("task a delivered %v, log %v", onA, e.ids(a))
	}
	e.fake.reset()
	e.pass()
	if got := e.fake.events(); len(got) != 0 {
		t.Fatalf("second pass delivered %v", got)
	}
}

// AC2
func TestDeliverParksAfterFiveAttempts(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a, b := e.newTask("a"), e.newTask("b")
	e.note(a)
	e.note(a)
	e.note(b)
	idsA := e.ids(a)
	e.fake.fn = func(c call) error {
		if c.event == idsA[1] {
			return errors.New("boom")
		}
		return nil
	}
	if r := e.deliver(context.Background()); r.code != 1 {
		t.Fatalf("exit %d, want 1 after a park: %+v", r.code, r)
	}
	n := 0
	for _, id := range e.fake.events() {
		if id == idsA[1] {
			n++
		}
		if id == idsA[2] {
			t.Fatal("a's third event was delivered past the parked one")
		}
	}
	if n != 5 {
		t.Fatalf("%d attempts, want 5", n)
	}
	if want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}; len(e.sleeps) != 4 ||
		e.sleeps[0] != want[0] || e.sleeps[1] != want[1] || e.sleeps[2] != want[2] || e.sleeps[3] != want[3] {
		t.Fatalf("waits %v, want %v", e.sleeps, want)
	}
	delivered := map[string]bool{}
	for _, c := range e.fake.calls {
		delivered[c.event] = true
	}
	for _, id := range e.ids(b) {
		if !delivered[id] {
			t.Fatalf("b's event %s was not delivered", id)
		}
	}
	var taskID string
	err := hookstate.Update(e.statePath(), func(s *hookstate.State) error {
		for k, m := range s.Parked {
			p, ok := m[idsA[1]]
			if !ok || p.Attempts != 5 || !strings.Contains(p.Reason, "boom") {
				t.Errorf("parked %v", s.Parked)
			}
			taskID = k
		}
		delete(s.Parked, taskID)
		return nil
	})
	if err != nil || taskID == "" {
		t.Fatalf("%v %q", err, taskID)
	}
	e.fake.fn = nil
	e.fake.reset()
	e.pass()
	if got := e.fake.events(); !eq(got, idsA[1:]) {
		t.Fatalf("after unparking got %v, want %v", got, idsA[1:])
	}
}

// AC3
func TestRetryWait(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	for i, w := range want {
		if got := retryWait(i + 1); got != w {
			t.Errorf("retryWait(%d) = %v, want %v", i+1, got, w)
		}
	}
	for _, n := range []int{10, 11, 100, 1 << 30} {
		if got := retryWait(n); got > 5*time.Minute || n >= 10 && got != 5*time.Minute {
			t.Errorf("retryWait(%d) = %v", n, got)
		}
	}
}

// AC4
func TestDeliverKilledMidPass(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	e.note(a)
	e.note(a)
	ids := e.ids(a)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.fake.fn = func(c call) error {
		if c.event == ids[2] {
			cancel()
			return ctx.Err()
		}
		return nil
	}
	if r := e.deliver(ctx); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if got := e.fake.events(); !eq(got, ids) {
		t.Fatalf("first run %v, want %v", got, ids)
	}
	e.fake.fn = nil
	e.fake.reset()
	e.pass()
	got := e.fake.events()
	if len(got) == 0 || got[len(got)-1] != ids[2] || len(got) > 2 || (len(got) == 2 && got[0] != ids[1]) {
		t.Fatalf("second run %v: want event 3, and event 2 at most once more", got)
	}
	if got[0] == ids[0] {
		t.Fatalf("event 1 repeated: %v", got)
	}
	if len(got) != 1 {
		t.Fatalf("event 2 was saved after delivery but was repeated: %v", got)
	}
}

// AC5
func TestDeliverNewHookStartsAtTips(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	a := e.newTask("a")
	e.note(a)
	e.pass()
	if got := e.fake.events(); len(got) != 0 {
		t.Fatalf("a new hook delivered history: %v", got)
	}
	e.note(a)
	e.pass()
	if got := e.fake.events(); len(got) != 1 {
		t.Fatalf("got %v, want the one new event", got)
	}
	s := newDeliverEnv(t, fromStart(queuedHook))
	x := s.newTask("x")
	s.note(x)
	s.pass()
	if got := s.fake.events(); !eq(got, s.ids(x)) {
		t.Fatalf("from start got %v, want %v", got, s.ids(x))
	}
}

// AC3
func TestDeliverDepthAboveMaxDepthIsSkippedNotParked(t *testing.T) {
	e := newDeliverEnv(t, strings.Replace(fromStart(queuedHook), `"run"`, `"maxDepth":2,"run"`, 1))
	a := e.newTask("a")
	e.env["RIG_HOOK_EVENT"], e.env["RIG_HOOK_TASK"], e.env["RIG_HOOK_DEPTH"] = "01ELSEWHERE", a, "2"
	e.note(a)
	delete(e.env, "RIG_HOOK_EVENT")
	e.note(a)
	ids := e.ids(a)
	if c := e.events(a)[1].Cause; c == nil || c.Depth != 3 {
		t.Fatalf("setup: cause %+v", c)
	}
	r := e.deliver(context.Background())
	if r.code != 1 {
		t.Fatalf("exit %d, want 1: %+v", r.code, r)
	}
	if got := e.fake.events(); !eq(got, []string{ids[0], ids[2]}) {
		t.Fatalf("delivered %v, want the first and last of %v", got, ids)
	}
	if want := "rig hooks deliver: q: skipped " + ids[1] + " of a: depth 3 exceeds maxDepth 2\n"; !strings.Contains(r.errOut, want) {
		t.Fatalf("stderr %q, want %q", r.errOut, want)
	}
	st, err := hookstate.Load(e.statePath())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Parked) != 0 {
		t.Fatalf("parked: %+v", st.Parked)
	}
	if r := e.deliver(context.Background()); r.code != 0 || len(e.fake.events()) != 2 {
		t.Fatalf("second pass %+v, deliveries %v", r, e.fake.events())
	}
}

// AC4
func TestDeliverSelectorErrorIsSkipped(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	e.note(a)
	w, err := e.openWork(t)
	if err != nil {
		t.Fatal(err)
	}
	d := &deliverer{wf: w, runner: e.fake}
	bad := store.FeedItem{Event: store.Event{ID: "E1", Kind: store.KindTransition, Data: []byte("{nope")}}
	if out := d.deliver(context.Background(), 0, bad); out.kind != outDropped || out.reason == "" {
		t.Fatalf("outcome %+v, want dropped", out)
	}
	good := store.FeedItem{Event: e.events(a)[1]}
	if out := d.deliver(context.Background(), 0, good); out.kind != outDelivered {
		t.Fatalf("next event outcome %+v", out)
	}
}

func (e *deliverEnv) openWork(t *testing.T) (*workflow.Workflow, error) {
	t.Helper()
	a := &app{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, cwd: e.repo, now: tick(),
		getenv: func(k string) string { return e.env[k] }}
	a.store = a.openStore
	w, err := a.openWorkPlain(context.Background(), e.repo, true)
	if err != nil {
		return nil, err
	}
	return w.wf, nil
}

// AC1
func TestDeliverExitCodeAfterPark(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	if r := e.deliver(context.Background()); r.code != 0 {
		t.Fatalf("nothing parked: %+v", r)
	}
	e.note(a)
	e.fake.fn = func(call) error { return errors.New("boom") }
	if r := e.deliver(context.Background()); r.code != 1 {
		t.Fatalf("parked: %+v", r)
	}
	// The park stays in the state, but a later pass parks nothing new.
	if r := e.deliver(context.Background()); r.code != 0 {
		t.Fatalf("nothing new parked: %+v", r)
	}
}

// AC1
func TestDeliverExitCodeExit2CauseWinsOverPark(t *testing.T) {
	f := newDeliverEnv(t, twoHooks)
	f.newTask("t")
	f.brokenState("a")
	f.fake.fn = func(call) error { return errors.New("boom") }
	if r := f.deliver(context.Background()); r.code != 2 {
		t.Fatalf("exit-2 cause and a park: %+v", r)
	}
}

// AC2
func TestDeliverJSON(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	e.note(a)
	ids := e.ids(a)
	e.fake.fn = func(c call) error {
		if c.event == ids[1] {
			return errors.New("boom")
		}
		return nil
	}
	r := e.deliver(context.Background(), "--json")
	if r.code != 1 {
		t.Fatalf("exit %d: %+v", r.code, r)
	}
	var got struct {
		Parked  []map[string]any `json:"parked"`
		Skipped []map[string]any `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(r.out), &got); err != nil {
		t.Fatalf("%v: %q", err, r.out)
	}
	if len(got.Parked) != 1 || got.Skipped == nil || len(got.Skipped) != 0 {
		t.Fatalf("got %+v", got)
	}
	p := got.Parked[0]
	if p["hook"] != "q" || p["task"] != "a" || p["event"] != ids[1] || p["attempts"] != float64(5) ||
		!strings.Contains(p["reason"].(string), "boom") {
		t.Fatalf("parked item %v", p)
	}
}

// AC2
func TestDeliverJSONFollowIsUsageError(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	if r := e.deliver(context.Background(), "--json", "--follow"); r.code != 2 {
		t.Fatalf("--json --follow exit %d", r.code)
	}
}

// AC5
func TestDeliverSaveKeepsOtherLogsMoved(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	e.newTask("b")
	e.pass()
	e.note(a)
	e.fake.reset()
	aLog := ""
	e.fake.fn = func(c call) error {
		aLog = gitref.TasksPrefix + c.task
		return hookstate.Update(e.statePath(), func(s *hookstate.State) error {
			for n, pos := range s.Cursor.Logs {
				if n != aLog {
					pos.Count += 100 // as hooks skip moves a log
					s.Cursor.Logs[n] = pos
				}
			}
			return nil
		})
	}
	e.pass()
	st, err := hookstate.Load(e.statePath())
	if err != nil {
		t.Fatal(err)
	}
	moved := 0
	for n, pos := range st.Cursor.Logs {
		if n != aLog && pos.Count >= 100 {
			moved++
		}
	}
	if moved != 1 {
		t.Fatalf("cursor %+v: the other log's move was undone", st.Cursor.Logs)
	}
}

// AC6
func TestDeliverFromNowWarnsOnce(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	if r := e.pass(); strings.Contains(r.errOut, "starting at") {
		t.Fatalf("nothing to miss, yet %q", r.errOut)
	}
	f := newDeliverEnv(t, queuedHook)
	a := f.newTask("a")
	f.note(a)
	r := f.pass()
	want := fmt.Sprintf("rig hooks deliver: q: starting at the current tips; %d earlier matching events will not be delivered (run rig hooks init q when you add a hook, or set \"from\": \"start\")\n", len(f.ids(a)))
	if r.errOut != want {
		t.Fatalf("stderr %q, want %q", r.errOut, want)
	}
	if got := f.fake.events(); len(got) != 0 {
		t.Fatalf("delivered %v", got)
	}
	if r := f.pass(); r.errOut != "" {
		t.Fatalf("second pass stderr %q", r.errOut)
	}
}

// AC13
func TestDeliverNoMaxDepthIsUncapped(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	e.env["RIG_HOOK_EVENT"], e.env["RIG_HOOK_TASK"], e.env["RIG_HOOK_DEPTH"] = "01ELSEWHERE", a, "2"
	e.note(a)
	delete(e.env, "RIG_HOOK_EVENT")
	ids := e.ids(a)
	if c := e.events(a)[1].Cause; c == nil || c.Depth != 3 {
		t.Fatalf("setup: cause %+v", c)
	}
	e.pass()
	if got := e.fake.events(); !eq(got, ids) {
		t.Fatalf("delivered %v, want all of %v", got, ids)
	}
}

// AC7
func TestDeliverFiltersByWorkflow(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	st, err := gitref.Open(git.Repo{Dir: e.repo}, store.Options{Actor: "tester", Now: tick()})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateTask(context.Background(), store.NewTask{Slug: "o", Initial: "open", Workflow: store.WorkflowRef{Name: "other", Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	e.mustRig("note", "add", "--kind", "decision", "--text", "repo")
	e.pass()
	byTask := map[string]int{}
	for _, c := range e.fake.calls {
		byTask[c.task]++
	}
	if byTask[other.ID] != 0 {
		t.Fatalf("the other workflow's task was delivered: %v", byTask)
	}
	if byTask[""] != 1 || len(e.fake.calls) != 2 {
		t.Fatalf("want a's created event and the repository note, got %v (%s)", byTask, a)
	}
}

// AC8
func TestDeliverRunsInRepositoryRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	out := filepath.Join(t.TempDir(), "out")
	argv, _ := json.Marshal([]string{"sh", "-c", `pwd > "$1"; echo "depth=$RIG_HOOK_DEPTH" >> "$1"`, "sh", out})
	hook := `{"name":"q","mode":"queued","from":"start","on":"kind:created","run":` + string(argv) + `}`
	e := newHookEnv(t, func(string, string) string { return hook })
	e.newTask("a")
	wt := filepath.Join(filepath.Dir(e.repo), "wt")
	gitc(t, e.repo, "worktree", "add", "-q", "-b", "side", wt)
	var stdout, stderr bytes.Buffer
	a := &app{stdout: &stdout, stderr: &stderr, cwd: wt, now: tick(), getenv: func(k string) string { return e.env[k] }}
	a.store = a.openStore
	if code := a.run(context.Background(), []string{"hooks", "deliver", "--repo", wt}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the hook did not run: %v (%s)", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	want, _ := filepath.EvalSymlinks(e.repo)
	got, _ := filepath.EvalSymlinks(lines[0])
	if got != want || lines[1] != "depth=0" {
		t.Fatalf("pwd %q depth %q, want %q depth=0", lines[0], lines[1], want)
	}
}

// AC9
func TestDeliverSkipsHookHeldByLiveRunner(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	dir := filepath.Dir(e.statePath())
	l, err := acquireLease(dir, "q")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	r := e.pass()
	if got := e.fake.events(); len(got) != 0 {
		t.Fatalf("delivered %v while the lease was held", got)
	}
	if strings.Count(r.errOut, "skipped") != 1 {
		t.Fatalf("stderr %q", r.errOut)
	}
	if st, _ := hookstate.Load(e.statePath()); st != nil {
		t.Fatalf("state written: %+v", st)
	}
}

// AC10
func TestDeliverRunsNoInlineHooksAndMoveNoQueuedHook(t *testing.T) {
	inline := `{"name":"i","on":"kind:*","run":[` + `"INLINE"` + `],"env":["RIG_CMD_HELPER","RIG_CMD_EXIT"]}`
	exe, _ := os.Executable()
	b, _ := json.Marshal(exe)
	e := newDeliverEnv(t, fromStart(queuedHook)+","+strings.Replace(inline, `"INLINE"`, string(b), 1))
	a := e.newTask("a")
	e.mustRig("task", "move", a, "stopped", "--reason", "r")
	if got := e.fake.events(); len(got) != 0 {
		t.Fatalf("a write ran the queued hook: %v", got)
	}
	before := len(e.delivered())
	if before == 0 {
		t.Fatal("setup: the inline hook did not run for the writes")
	}
	e.pass()
	if len(e.fake.events()) != len(e.ids(a)) {
		t.Fatalf("queued deliveries %v", e.fake.events())
	}
	if after := len(e.delivered()); after != before {
		t.Fatalf("deliver ran an inline hook: %d -> %d", before, after)
	}
	for _, c := range e.fake.calls {
		if c.env["RIG_HOOK_NAME"] != "q" {
			t.Fatalf("hook %q ran", c.env["RIG_HOOK_NAME"])
		}
	}
}

// AC10: a queued hook whose run is the test binary leaves a marker if the
// inline path runs it; a write must leave none.
func TestDeliverMoveRunsNoQueuedHookInline(t *testing.T) {
	exe, _ := os.Executable()
	b, _ := json.Marshal(exe)
	hook := `{"name":"q","mode":"queued","on":"kind:*","run":[` + string(b) + `],"env":["RIG_CMD_HELPER","RIG_CMD_EXIT"]}`
	e := newDeliverEnv(t, hook)
	a := e.newTask("a")
	e.mustRig("task", "move", a, "stopped", "--reason", "r")
	if got := e.delivered(); len(got) != 0 {
		t.Fatalf("a write ran the queued hook inline: %v", got)
	}
}

// brokenState makes hook name's state file invalid JSON.
func (e *deliverEnv) brokenState(name string) {
	e.t.Helper()
	p := hookstate.Path(filepath.Join(e.repo, ".git"), "hk", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{not json"), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *deliverEnv) callsBy(name string) int {
	n := 0
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	for _, c := range e.fake.calls {
		if c.env["RIG_HOOK_NAME"] == name {
			n++
		}
	}
	return n
}

const twoHooks = `{"name":"a","mode":"queued","from":"start","on":"kind:*","run":["x"]},{"name":"b","mode":"queued","from":"start","on":"kind:*","run":["x"]}`

// AC1
func TestDeliverOneHooksStateErrorDoesNotStopTheRest(t *testing.T) {
	e := newDeliverEnv(t, twoHooks)
	e.newTask("t")
	e.brokenState("a")
	r := e.deliver(context.Background())
	if r.code != 2 {
		t.Fatalf("exit %d, want 2: %+v", r.code, r)
	}
	if e.callsBy("b") == 0 || e.callsBy("a") != 0 {
		t.Fatalf("b %d a %d deliveries", e.callsBy("b"), e.callsBy("a"))
	}
	if strings.Count(r.errOut, "rig hooks deliver: a:") != 1 {
		t.Fatalf("stderr %q", r.errOut)
	}
}

// AC2
func TestDeliverFollowKeepsRunningPastStateError(t *testing.T) {
	e := newDeliverEnv(t, twoHooks)
	e.newTask("t")
	e.brokenState("a")
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &errOut, cwd: e.repo, now: tick(),
		getenv: func(k string) string { return e.env[k] }}
	a.store = a.openStore
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- a.run(ctx, []string{"hooks", "deliver", "--follow", "--repo", e.repo}) }()
	// Passes run at 0 s, 1 s and 2 s.
	select {
	case code := <-done:
		t.Fatalf("runner exited with %d: %s", code, errOut.String())
	case <-time.After(2500 * time.Millisecond):
	}
	if e.callsBy("b") == 0 {
		t.Fatal("b got nothing")
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}
	if n := strings.Count(errOut.String(), "rig hooks deliver: a:"); n != 1 {
		t.Fatalf("a's error logged %d times: %q", n, errOut.String())
	}
}

// acquireLease is a single look by a caller of its own, with no machine id.
func acquireLease(dir, hook string) (*hookstate.Lease, error) {
	return new(hookstate.Watch).Acquire(dir, hook, "")
}

// AC3
func TestDeliverTakenOverLeaseIsDropped(t *testing.T) {
	dir := t.TempDir()
	l, err := acquireLease(dir, "q")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := json.Marshal(hookstate.Holder{PID: os.Getpid(), Token: "someone-else", Beat: time.Now()})
	if err := os.WriteFile(filepath.Join(dir, "q.lease"), other, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.Touch(); !errors.Is(err, hookstate.ErrTakenOver) {
		t.Fatalf("Touch = %v, want ErrTakenOver", err)
	}
	old := leaseTouchEvery
	leaseTouchEvery = 5 * time.Millisecond
	defer func() { leaseTouchEvery = old }()
	var errOut bytes.Buffer
	d := &deliverer{a: &app{stderr: &errOut}, leases: map[string]*hookstate.Lease{"q": l}}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); d.heartbeat(stop) }()
	waitFor(t, 5*time.Second, func() bool { d.mu.Lock(); defer d.mu.Unlock(); return len(d.leases) == 0 }, "lease dropped")
	close(stop)
	<-done
}

// takeLease replaces hook q's lease with another holder's, through hookstate
// so each step runs under the lease lock and a heartbeat Touch cannot undo
// it: the runner's own lease (seen through onLease) is released and the lease
// acquired anew. It takes over once.
func (e *deliverEnv) takeLease() {
	e.t.Helper()
	e.takeMu.Lock()
	defer e.takeMu.Unlock()
	if e.taken || e.q == nil {
		return
	}
	e.taken = true
	if err := e.q.Release(); err != nil {
		e.t.Error(err)
		return
	}
	other, err := acquireLease(filepath.Dir(e.statePath()), "q")
	if err != nil {
		e.t.Error(err)
		return
	}
	e.t.Cleanup(func() { _ = other.Release() })
}

// takeoverSetup is hook q with its state created and two events pending.
func takeoverSetup(t *testing.T) (*deliverEnv, []byte) {
	t.Helper()
	e := newDeliverEnv(t, queuedHook)
	a := e.newTask("a")
	e.pass()
	e.note(a)
	e.note(a)
	before, err := os.ReadFile(e.statePath())
	if err != nil {
		t.Fatal(err)
	}
	return e, before
}

func (e *deliverEnv) assertNoWrite(before []byte) {
	e.t.Helper()
	after, err := os.ReadFile(e.statePath())
	if err != nil || !bytes.Equal(before, after) {
		e.t.Fatalf("state changed after a takeover: %v\nbefore %s\nafter  %s", err, before, after)
	}
}

// AC6
func TestDeliverTakeoverMidPassWritesNothing(t *testing.T) {
	e, before := takeoverSetup(t)
	old := leaseTouchEvery
	leaseTouchEvery = time.Hour
	defer func() { leaseTouchEvery = old }()
	e.fake.reset()
	e.fake.fn = func(call) error { e.takeLease(); return nil }
	r := e.deliver(context.Background())
	if r.code != 0 {
		t.Fatalf("exit %d, want 0: %+v", r.code, r)
	}
	if n := len(e.fake.events()); n != 1 {
		t.Fatalf("%d programs ran, want 1", n)
	}
	e.assertNoWrite(before)
	if n := strings.Count(r.errOut, "taken over"); n != 1 || strings.Count(r.errOut, "\n") != 1 {
		t.Fatalf("stderr %q, want one takeover line", r.errOut)
	}
}

func cursorCountOf(t *testing.T, state []byte) int {
	t.Helper()
	var s hookstate.State
	if err := json.Unmarshal(state, &s); err != nil {
		t.Fatal(err)
	}
	n := 0
	if s.Cursor != nil {
		for _, p := range s.Cursor.Logs {
			n += p.Count
		}
	}
	return n
}

func cursorCount(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return cursorCountOf(t, b)
}

// AC7
func TestDeliverTakeoverSeenByHeartbeatStopsBacklog(t *testing.T) {
	e, before := takeoverSetup(t)
	old := leaseTouchEvery
	leaseTouchEvery = 10 * time.Millisecond
	defer func() { leaseTouchEvery = old }()
	e.fake.reset()
	// The takeover lands after the first event's cursor save succeeded and
	// before the second program: the heartbeat drops the lease meanwhile.
	// Only the R2 check before d.deliver can stop the second program.
	afterCursorSave = func(string) { e.takeLease(); time.Sleep(300 * time.Millisecond) }
	r := e.deliver(context.Background())
	if r.code != 0 {
		t.Fatalf("exit %d, want 0: %+v", r.code, r)
	}
	if n := len(e.fake.events()); n != 1 {
		t.Fatalf("%d programs ran, want 1", n)
	}
	if got, want := cursorCount(t, e.statePath()), cursorCountOf(t, before)+1; got != want {
		t.Fatalf("cursor at %d events, want %d (the first event's)", got, want)
	}
	if n := strings.Count(r.errOut, "taken over"); n != 1 {
		t.Fatalf("stderr %q, want one takeover line", r.errOut)
	}
}

// breakWrites makes the next write of the state file at path fail: a
// directory where the file was (Unix; chmod on the directory would also stop
// the lease being released), a read-only file on Windows.
func breakWrites(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
		return
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// AC8
func TestDeliverFailedStateWriteExitsTwo(t *testing.T) {
	for _, tc := range []struct {
		name     string
		programs int // runs of the program before the write fails
		fail     bool
	}{{"save", 1, false}, {"park", deliverAttempts, true}} {
		for _, mode := range []string{"oneshot", "follow"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				e := newDeliverEnv(t, queuedHook)
				a := e.newTask("a")
				e.pass()
				e.note(a)
				broken := false
				e.fake.reset()
				e.fake.fn = func(call) error {
					if !broken {
						broken = true
						breakWrites(t, e.statePath())
					}
					if tc.fail {
						return errors.New("boom")
					}
					return nil
				}
				args := []string{}
				if mode == "follow" {
					args = append(args, "--follow")
				}
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				r := e.deliver(ctx, args...)
				if r.code != 2 || ctx.Err() != nil {
					t.Fatalf("exit %d (timed out %v), want 2: %s", r.code, ctx.Err() != nil, r.errOut)
				}
				if n := len(e.fake.events()); n != tc.programs {
					t.Fatalf("%d programs ran, want %d", n, tc.programs)
				}
				if _, err := os.Stat(filepath.Join(filepath.Dir(e.statePath()), "q.lease")); !os.IsNotExist(err) {
					t.Fatalf("lease not released: %v", err)
				}
			})
		}
	}
}

// AC9
func TestDeliverFollowLogsLeaseErrorOnce(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	e.newTask("a")
	dir := filepath.Dir(e.statePath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		lease := filepath.Join(dir, "q.lease")
		if err := os.WriteFile(lease, []byte("{not json"), 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(lease, 0o644) })
	} else {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory modes")
		}
		if err := os.WriteFile(filepath.Join(dir, "q.lease.lock"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	_, err1 := acquireLease(dir, "q")
	_, err2 := acquireLease(dir, "q")
	if err1 == nil || err2 == nil || err1.Error() == err2.Error() {
		t.Fatalf("setup: want two failures with different text, got %v and %v", err1, err2)
	}
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &errOut, cwd: e.repo, now: tick(),
		getenv: func(k string) string { return e.env[k] }}
	a.store = a.openStore
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- a.run(ctx, []string{"hooks", "deliver", "--follow", "--repo", e.repo}) }()
	// Passes run at 0 s, 1 s and 2 s.
	select {
	case code := <-done:
		t.Fatalf("runner exited with %d: %s", code, errOut.String())
	case <-time.After(2500 * time.Millisecond):
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}
	if n := strings.Count(errOut.String(), "rig hooks deliver: q:"); n != 1 {
		t.Fatalf("the lease error was logged %d times: %q", n, errOut.String())
	}
}

// The runner's environment and the lease heartbeat.
func TestDeliverEnvAndHeartbeat(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	old := leaseTouchEvery
	leaseTouchEvery = 10 * time.Millisecond
	defer func() { leaseTouchEvery = old }()
	dir := filepath.Dir(e.statePath())
	var first, last time.Time
	e.fake.fn = func(call) error {
		first, _, _ = hookstate.Beat(dir, "q")
		time.Sleep(200 * time.Millisecond)
		last, _, _ = hookstate.Beat(dir, "q")
		return nil
	}
	e.pass()
	if !last.After(first) {
		t.Fatalf("no heartbeat during the hook: %v then %v", first, last)
	}
	c := e.fake.calls[0]
	if c.env["RIG_HOOK_DEPTH"] != "0" || c.env["RIG_ACTOR"] != "hook:q" || c.env["RIG_HOOK_NAME"] != "q" || c.env["RIG_HOOK_TASK"] == "" || c.env["RIG_HOOK_EVENT"] != c.event {
		t.Fatalf("env %v", c.env)
	}
	if c.argv[1] != a {
		t.Fatalf("argv %v: {short} not substituted", c.argv)
	}
	if want, _ := filepath.EvalSymlinks(e.repo); c.dir != want && c.dir != e.repo {
		t.Fatalf("runner dir %q, want %q", c.dir, e.repo)
	}
	if _, err := os.Stat(filepath.Join(dir, "q.lease")); !os.IsNotExist(err) {
		t.Fatalf("lease not released: %v", err)
	}
}

// AC11
func TestDeliverFollowDeliversAndExitsOnSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGTERM")
	}
	out := filepath.Join(t.TempDir(), "out")
	argv, _ := json.Marshal([]string{"sh", "-c", `cat >> "$1"; echo >> "$1"`, "sh", out})
	hook := `{"name":"q","mode":"queued","on":"kind:*","run":` + string(argv) + `}`
	e := newHookEnv(t, func(string, string) string { return hook })
	a := e.newTask("a")
	statePath := hookstate.Path(filepath.Join(e.repo, ".git"), "hk", "q")
	bin := filepath.Join(t.TempDir(), "rig")
	if b, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	cmd := exec.CommandContext(context.Background(), bin, "hooks", "deliver", "--follow", "--repo", e.repo)
	cmd.Env = append(os.Environ(), "RIG_WORKFLOW="+e.env["RIG_WORKFLOW"], "RIG_ACTOR=tester", "HOME="+t.TempDir())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() { _ = cmd.Process.Kill() }()
	lease := filepath.Join(filepath.Dir(statePath), "q.lease")
	waitFor(t, 10*time.Second, func() bool { _, err := os.Stat(lease); return err == nil }, "lease")
	waitFor(t, 5*time.Second, func() bool { st, _ := hookstate.Load(statePath); return st != nil && st.Cursor != nil }, "baseline")
	start := time.Now()
	e.mustRig("note", "add", a, "--kind", "decision", "--text", "t")
	waitFor(t, 3*time.Second, func() bool { b, _ := os.ReadFile(out); return len(b) > 0 }, "delivery")
	t.Logf("delivered after %v", time.Since(start))
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("exit: %v\n%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not exit on SIGTERM")
	}
	if _, err := os.Stat(lease); !os.IsNotExist(err) {
		t.Fatalf("lease file remains: %v", err)
	}
}

func waitFor(t *testing.T, d time.Duration, ok func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// hookNameOf is the hook a fake-runner call was made for.
func hookNameOf(c call) string { return c.env["RIG_HOOK_NAME"] }

// AC1 (task 78)
func TestDeliverFailingHookDoesNotDelayAnother(t *testing.T) {
	e := newDeliverEnv(t, twoHooks)
	e.newTask("t")
	bRan := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	bBeforePark := false
	e.fake.fn = func(c call) error {
		if hookNameOf(c) == "b" {
			once.Do(func() { close(bRan) })
			return nil
		}
		return errors.New("boom")
	}
	// a's retry wait lasts until b has run; it gives up after 5 s.
	deliverSleep = func(ctx context.Context, _ time.Duration) bool {
		select {
		case <-bRan:
			mu.Lock()
			bBeforePark = true
			mu.Unlock()
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
			return false
		}
		return true
	}
	r := e.deliver(context.Background())
	mu.Lock()
	defer mu.Unlock()
	if !bBeforePark {
		t.Fatalf("b did not run while a was retrying: %+v", r)
	}
	if r.code != 1 || e.callsBy("a") != deliverAttempts {
		t.Fatalf("exit %d, a ran %d times: %+v", r.code, e.callsBy("a"), r)
	}
}

// AC3 (task 78)
func TestDeliverExitCodeIsHighestOfWorkers(t *testing.T) {
	e := newDeliverEnv(t, twoHooks)
	e.newTask("t")
	e.fake.fn = func(c call) error {
		if hookNameOf(c) == "a" {
			return errors.New("boom")
		}
		return nil
	}
	if r := e.deliver(context.Background()); r.code != 1 {
		t.Fatalf("a parked, b clean: %+v", r)
	}
	e.brokenState("b")
	e.note(e.newTask("u"))
	if r := e.deliver(context.Background()); r.code != 2 {
		t.Fatalf("a parked, b broken: %+v", r)
	}
}

// AC5 (task 78)
func TestDeliverFollowCancelReleasesEveryLeaseOnce(t *testing.T) {
	e := newDeliverEnv(t, twoHooks)
	e.newTask("t")
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &syncWriter{w: &errOut}, cwd: e.repo, now: tick(),
		getenv: func(k string) string { return e.env[k] }}
	a.store = a.openStore
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- a.run(ctx, []string{"hooks", "deliver", "--follow", "--repo", e.repo}) }()
	waitFor(t, 5*time.Second, func() bool { return e.callsBy("a") > 0 && e.callsBy("b") > 0 }, "both hooks to deliver")
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not return after cancel")
	}
	dir := filepath.Dir(hookstate.Path(filepath.Join(e.repo, ".git"), "hk", "a"))
	for _, n := range []string{"a", "b"} {
		if _, err := os.Stat(filepath.Join(dir, n+".lease")); !os.IsNotExist(err) {
			t.Fatalf("lease %s not released: %v", n, err)
		}
	}
	if strings.Contains(errOut.String(), "release lease") {
		t.Fatalf("release failed: %q", errOut.String())
	}
}

// syncWriter serialises writes so a test can read a buffer other goroutines write.
type syncWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// AC2 (task 85)
func TestDeliverTakeoverAfterSaveStopsNextProgram(t *testing.T) {
	e, before := takeoverSetup(t)
	old := leaseTouchEvery
	leaseTouchEvery = time.Hour
	defer func() { leaseTouchEvery = old }()
	e.fake.reset()
	afterCursorSave = func(string) { e.takeLease() }
	r := e.deliver(context.Background())
	if r.code != 0 {
		t.Fatalf("exit %d, want 0: %+v", r.code, r)
	}
	if n := len(e.fake.events()); n != 1 {
		t.Fatalf("%d programs ran, want 1", n)
	}
	if got, want := cursorCount(t, e.statePath()), cursorCountOf(t, before)+1; got != want {
		t.Fatalf("cursor at %d events, want %d", got, want)
	}
	if n := strings.Count(r.errOut, "taken over"); n != 1 {
		t.Fatalf("stderr %q, want one takeover line", r.errOut)
	}
}

// AC3 (task 85)
func TestDeliverTakeoverDuringFailedAttemptStopsRetries(t *testing.T) {
	e, before := takeoverSetup(t)
	old := leaseTouchEvery
	leaseTouchEvery = time.Hour
	defer func() { leaseTouchEvery = old }()
	e.fake.reset()
	e.fake.fn = func(call) error { e.takeLease(); return errors.New("boom") }
	r := e.deliver(context.Background())
	if r.code != 0 {
		t.Fatalf("exit %d, want 0: %+v", r.code, r)
	}
	if n := len(e.fake.events()); n != 1 {
		t.Fatalf("%d programs ran, want 1", n)
	}
	e.assertNoWrite(before)
	if n := strings.Count(r.errOut, "taken over"); n != 1 {
		t.Fatalf("stderr %q, want one takeover line", r.errOut)
	}
}

// AC4 (task 85)
func TestDeliverFollowWithNoQueuedHooksWaits(t *testing.T) {
	e := newDeliverEnv(t, "")
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &syncWriter{w: &errOut}, cwd: e.repo, now: tick(),
		getenv: func(k string) string { return e.env[k] }}
	a.store = a.openStore
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- a.run(ctx, []string{"hooks", "deliver", "--follow", "--repo", e.repo}) }()
	select {
	case code := <-done:
		t.Fatalf("returned %d before interrupt: %q", code, errOut.String())
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not return after cancel")
	}
	if n := strings.Count(errOut.String(), "no queued hooks in workflow"); n != 1 || !strings.Contains(errOut.String(), "waiting until interrupted") {
		t.Fatalf("stderr %q", errOut.String())
	}
	if r := e.deliver(context.Background()); r.code != 0 {
		t.Fatalf("one-shot exit %d: %+v", r.code, r)
	}
}

// startFollow builds rig and starts hooks deliver --follow through wrap (a
// command prefix) on a hook that records its pid and its child's, then hangs.
func startFollow(t *testing.T, wrap ...string) (e *hookEnv, cmd *exec.Cmd, done chan error, lease string, pids []int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("SIGHUP")
	}
	// A caught signal is reset to its default in a child, so rig does not
	// inherit an ignored SIGHUP from whatever runs the tests.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(sig) })
	out := filepath.Join(t.TempDir(), "pids")
	argv, _ := json.Marshal([]string{"sh", "-c", `sleep 60 & echo "$$ $!" > "$1.tmp"; mv "$1.tmp" "$1"; wait`, "sh", out})
	hook := `{"name":"q","mode":"queued","from":"start","on":"kind:*","run":` + string(argv) + `}`
	e = newHookEnv(t, func(string, string) string { return hook })
	e.newTask("a")
	bin := filepath.Join(t.TempDir(), "rig")
	if b, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	args := append(append([]string{}, wrap...), bin, "hooks", "deliver", "--follow", "--repo", e.repo)
	cmd = exec.CommandContext(context.Background(), args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "RIG_WORKFLOW="+e.env["RIG_WORKFLOW"], "RIG_ACTOR=tester", "HOME="+e.env["HOME"])
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done = make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		for _, pid := range pids {
			if running(pid) {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		}
	})
	waitFor(t, 20*time.Second, func() bool {
		b, err := os.ReadFile(out)
		if err != nil {
			return false
		}
		for _, f := range strings.Fields(string(b)) {
			n, err := strconv.Atoi(f)
			if err != nil {
				return false
			}
			pids = append(pids, n)
		}
		return true
	}, "the hook to start")
	lease = filepath.Join(e.repo, ".git", "rig", "hooks", "hk", "q.lease")
	return e, cmd, done, lease, pids
}

func running(pid int) bool {
	_, alive, err := proc.StartTime(pid)
	return err == nil && alive
}

func TestAuditC3SighupEndsHookAndReleasesLease(t *testing.T) {
	e, cmd, done, lease, pids := startFollow(t)
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("runner exit: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("did not exit on SIGHUP")
	}
	for _, pid := range pids {
		waitFor(t, 5*time.Second, func() bool { return !running(pid) }, "the hook and its child to end")
	}
	if _, err := os.Stat(lease); !os.IsNotExist(err) {
		t.Errorf("lease file remains: %v", err)
	}
	if st, err := hookstate.Load(hookstate.Path(filepath.Join(e.repo, ".git"), "hk", "q")); err != nil || (st != nil && st.Cursor != nil && len(st.Cursor.Logs) != 0) {
		t.Errorf("event was marked delivered: %+v %v", st, err)
	}
}

func TestAuditC3IgnoredSighupKeepsRunning(t *testing.T) {
	_, cmd, done, lease, pids := startFollow(t, "sh", "-c", `trap "" HUP; exec "$@"`, "sh")
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("runner ended: %v", err)
	case <-time.After(2 * time.Second):
	}
	if _, err := os.Stat(lease); err != nil || !running(pids[0]) {
		t.Fatalf("lease %v, hook running %v", err, running(pids[0]))
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("exit on SIGTERM: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("did not exit on SIGTERM")
	}
}

// foreignLease writes hook q's lease as another machine would: its pid is this
// process's, so it means nothing to the table but the machine and the beat.
func (e *deliverEnv) foreignLease(t *testing.T, age time.Duration, start uint64) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"pid": os.Getpid(), "start": start, "token": "x",
		"beat": time.Now().UTC().Add(-age), "machine": "elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(e.statePath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "q.lease"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAuditC4RunnerRespectsAnotherMachinesLease(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	e.foreignLease(t, 10*time.Second, 1) // its pid and start match nothing here
	r := e.pass()
	if got := e.fake.events(); len(got) != 0 || !strings.Contains(r.errOut, "q: skipped:") {
		t.Fatalf("delivered %v beside a fresh foreign lease: %+v", got, r)
	}
}

// simLooks puts the looks at a lease on a simulated clock. A pause lasts until
// n workers are pausing; then step, if any, runs with the simulated time since
// the start, and all go on. It returns that time as a function.
func simLooks(t *testing.T, n int, step func(at time.Duration)) (elapsed func() time.Duration) {
	t.Helper()
	oldNow, oldSleep := lookNow, lookSleep
	t.Cleanup(func() { lookNow, lookSleep = oldNow, oldSleep })
	var mu sync.Mutex
	start := time.Now()
	now, pausing, turn := start, 0, make(chan struct{})
	lookNow = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	elapsed = func() time.Duration { return lookNow().Sub(start) }
	lookSleep = func(ctx context.Context, d time.Duration) bool {
		mu.Lock()
		mine := turn
		pausing++
		last := pausing == n
		if last {
			now, pausing, turn = now.Add(d), 0, make(chan struct{})
		}
		mu.Unlock()
		if last {
			if step != nil {
				step(elapsed())
			}
			close(mine)
		}
		select {
		case <-mine:
		case <-ctx.Done():
		case <-time.After(20 * time.Second):
			t.Error("the workers do not wait side by side")
			return false
		}
		return ctx.Err() == nil
	}
	return elapsed
}

// AC11 b, --follow: the watch goes on over the passes.
func TestAuditC4WatchFollowTakesOverFromDeadHolder(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	e.foreignLease(t, 3*time.Minute, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	elapsed := simLooks(t, 1, func(at time.Duration) {
		if at > 2*hookstate.WatchFor {
			cancel()
		}
	})
	var ran time.Duration
	e.fake.fn = func(call) error { ran = elapsed(); cancel(); return nil }
	r := e.deliver(ctx, "--follow")
	if len(e.fake.events()) != 1 || ran != hookstate.WatchFor || strings.Count(r.errOut, "q: skipped:") != 1 {
		t.Fatalf("delivered %v at %v, want one event at %v: %+v", e.fake.events(), ran, hookstate.WatchFor, r)
	}
}

// AC11 a: this machine wakes beside a holder that is alive and mid-delivery.
func TestAuditC4WatchFollowLeavesLiveHolderAlone(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	e.foreignLease(t, time.Hour, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	simLooks(t, 1, func(at time.Duration) {
		switch at {
		case 20 * time.Second, 50 * time.Second:
			e.foreignLease(t, -at, 1)
		case 70 * time.Second: // the holder delivers the event and stops
			if got := e.fake.events(); len(got) != 0 {
				t.Errorf("delivered %v beside a live holder", got)
			}
			if err := os.Remove(filepath.Join(filepath.Dir(e.statePath()), "q.lease")); err != nil {
				t.Error(err)
			}
			e.pass()
		case 75 * time.Second:
			cancel()
		}
	})
	e.deliver(ctx, "--follow")
	if got := e.fake.events(); len(got) != 1 {
		t.Fatalf("%d deliveries, want 1: %v", len(got), got)
	}
}

const watchHooks = `{"name":"q","mode":"queued","from":"start","on":"kind:*","run":["x"]},{"name":"b","mode":"queued","from":"start","on":"kind:*","run":["x"]}`

// AC12
func TestAuditC4WatchFollowOtherHooksGoOn(t *testing.T) {
	e := newDeliverEnv(t, watchHooks)
	a := e.newTask("a")
	e.foreignLease(t, time.Hour, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan result, 1)
	go func() { done <- e.deliver(ctx, "--follow") }()
	waitFor(t, 10*time.Second, func() bool { return e.callsBy("b") == 1 }, "b's first event")
	e.note(a)
	waitFor(t, 10*time.Second, func() bool { return e.callsBy("b") == 2 }, "b's second event")
	cancel()
	if r := <-done; r.code != 0 || e.callsBy("q") != 0 {
		t.Fatalf("q ran %d times: %+v", e.callsBy("q"), r)
	}
}

// AC13
func TestAuditC4WatchOnceWaitsSideBySide(t *testing.T) {
	e := newDeliverEnv(t, watchHooks)
	e.newTask("a")
	e.foreignLease(t, time.Hour, 1)
	dir := filepath.Dir(e.statePath())
	b, err := os.ReadFile(filepath.Join(dir, "q.lease"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.lease"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	elapsed := simLooks(t, 2, nil)
	r := e.pass()
	if e.callsBy("q") != 1 || e.callsBy("b") != 1 || elapsed() != hookstate.WatchFor || strings.Count(r.errOut, "watching") != 2 {
		t.Fatalf("q %d, b %d after %v: %+v", e.callsBy("q"), e.callsBy("b"), elapsed(), r)
	}
}

// AC13: a changed lease ends the wait, even when the new beat looks old too.
func TestAuditC4WatchOnceSkipsWhenLeaseChanges(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	e.foreignLease(t, time.Hour, 1)
	elapsed := simLooks(t, 1, func(at time.Duration) {
		if at == 20*time.Second {
			e.foreignLease(t, 30*time.Minute, 1)
		}
	})
	r := e.pass()
	if len(e.fake.events()) != 0 || elapsed() != 20*time.Second || strings.Count(r.errOut, "q: skipped:") != 1 || r.code != 0 {
		t.Fatalf("delivered %v after %v: %+v", e.fake.events(), elapsed(), r)
	}
}

// leaseToken is the token in hook q's lease file.
func (e *deliverEnv) leaseToken() string {
	h, _, err := hookstate.Inspect(filepath.Dir(e.statePath()), "q")
	if err != nil || h == nil {
		return ""
	}
	return h.Token
}

// AC13, on the real clock: the wait ends long before the watch would.
func TestAuditC4WatchOnceInterrupted(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	e.foreignLease(t, time.Hour, 1)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	r := e.deliver(ctx)
	if took := time.Since(start); took > 20*time.Second || r.code != 0 || len(e.fake.events()) != 0 || e.leaseToken() != "x" {
		t.Fatalf("after %v: delivered %v, lease %q: %+v", took, e.fake.events(), e.leaseToken(), r)
	}
}

func (e *deliverEnv) leaseMachine(t *testing.T) string {
	t.Helper()
	var mine string
	old := onLease
	defer func() { onLease = old }()
	onLease = func(string, *hookstate.Lease) {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(e.statePath()), "q.lease"))
		if err != nil {
			t.Error(err)
			return
		}
		var h struct{ Machine string }
		if err := json.Unmarshal(b, &h); err != nil {
			t.Error(err)
		}
		mine = h.Machine
	}
	e.pass()
	return mine
}

func TestAuditC4NewLeaseRecordsMachine(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	got := e.leaseMachine(t)
	want, err := claim.MachineID(filepath.Join(e.env["HOME"], config.Dir))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && got != want {
		t.Fatalf("lease machine = %q, want %q", got, want)
	}
}

// AC6
func TestAuditC4NoMachineIDWorksAsBefore(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.env["HOME"], e.env["USERPROFILE"] = file, file
	e.foreignLease(t, 10*time.Second, 1)
	if got := e.leaseMachine(t); got != "" || len(e.fake.events()) != 1 {
		t.Fatalf("machine %q, delivered %v", got, e.fake.events())
	}
}

// otherWorkflowTask creates task "o" under the workflow name "old".
func (e *deliverEnv) otherWorkflowTask(t *testing.T) store.Task {
	t.Helper()
	st, err := gitref.Open(git.Repo{Dir: e.repo}, store.Options{Actor: "tester", Now: tick()})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CreateTask(context.Background(), store.NewTask{Slug: "o", Initial: "open", Workflow: store.WorkflowRef{Name: "old", Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestAuditC5DeliverSaysItPassedOverAnotherWorkflow(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.otherWorkflowTask(t)
	e.mustRig("note", "add", "o", "--kind", "decision", "--text", "t")
	r := e.deliver(context.Background(), "--json")
	const line = "rig hooks deliver: q: passed over 2 matching events of tasks created under another workflow: old\n"
	if r.code != 0 || r.out != `{"parked":[],"skipped":[]}`+"\n" || strings.Count(r.errOut, line) != 1 {
		t.Fatalf("%+v", r)
	}
	if r = e.pass(); strings.Contains(r.errOut, "passed over") {
		t.Fatalf("said it again for consumed events: %q", r.errOut)
	}
}

func TestAuditC5DeliverFollowSaysPassedOverOnce(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.otherWorkflowTask(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	looks := 0
	simLooks(t, 1, func(time.Duration) {
		switch looks++; looks {
		case 1: // a second matching event, after the first pass
			e.note("o")
		case 2:
			cancel()
		}
	})
	r := e.deliver(ctx, "--follow")
	if r.code != 0 || looks != 2 || strings.Count(r.errOut, "q: passed over") != 1 {
		t.Fatalf("looks %d: %+v", looks, r)
	}
}

func TestAuditC5DeliverPassedOverCountsOnlyMatches(t *testing.T) {
	e := newDeliverEnv(t, fromStart(strings.Replace(queuedHook, "kind:*", "kind:note", 1)))
	e.otherWorkflowTask(t)
	e.note("o") // the task now has one created and one note event
	if r := e.pass(); !strings.Contains(r.errOut, "q: passed over 1 matching events") {
		t.Fatalf("%+v", r)
	}
}

func TestAuditC3SighupSkipsAutoUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGHUP")
	}
	// Keeps the test process alive, and undoes an inherited ignore.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP)
	defer signal.Stop(sig)
	hup := func() {
		t.Helper()
		p, err := os.FindProcess(os.Getpid())
		if err == nil {
			err = p.Signal(syscall.SIGHUP)
		}
		if err != nil {
			t.Fatal(err)
		}
		<-sig
	}

	other, stopOther := runContext([]string{"status"})
	defer stopOther()
	hup()
	time.Sleep(100 * time.Millisecond)
	if other.Err() != nil {
		t.Fatal("SIGHUP cancelled rig status")
	}

	e := newDeliverEnv(t, "")
	cfg := filepath.Join(e.env["HOME"], config.Dir)
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"update":{"auto":"install"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	stderr := &syncWriter{w: &errOut}
	updates := 0
	a := &app{stdout: io.Discard, stderr: stderr, cwd: e.repo, now: tick(),
		getenv:    func(k string) string { return e.env[k] },
		exe:       func() (string, error) { return filepath.Join(e.env["HOME"], "rig"), nil },
		stderrTTY: func() bool { return true },
		autoRun:   func(context.Context, selfupdate.AutoOptions) { updates++ }}
	a.store = a.openStore
	args := []string{"hooks", "deliver", "--follow", "--repo", e.repo}
	ctx, stop := runContext(args)
	defer stop()
	done := make(chan int, 1)
	go func() { done <- a.runAndAutoUpdate(ctx, args) }()
	waitFor(t, 20*time.Second, func() bool {
		stderr.mu.Lock()
		defer stderr.mu.Unlock()
		return strings.Contains(errOut.String(), "waiting until interrupted")
	}, "the runner to wait")
	hup()
	select {
	case code := <-done:
		if code != 0 || updates != 0 {
			t.Fatalf("exit %d, update passes %d, want 0 and 0", code, updates)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("did not return on SIGHUP")
	}
}

// blockedWriter is a stderr that takes nothing until free is called; what it
// then takes goes to out.
type blockedWriter struct {
	entered, released chan struct{}
	enterOnce, once   sync.Once
	out               syncWriter

	mu   sync.Mutex
	seen []string // every write begun
}

func newBlockedWriter() *blockedWriter {
	return &blockedWriter{entered: make(chan struct{}), released: make(chan struct{}), out: syncWriter{w: &bytes.Buffer{}}}
}

func (b *blockedWriter) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.seen = append(b.seen, string(p))
	b.mu.Unlock()
	b.enterOnce.Do(func() { close(b.entered) })
	<-b.released
	return b.out.Write(p)
}

func (b *blockedWriter) free() { b.once.Do(func() { close(b.released) }) }

func (s *syncWriter) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.String()
}

func await(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// start runs a on args in the background. The cleanup frees w, cancels and
// waits, so a red test ends.
func (e *deliverEnv) start(w *blockedWriter, a *app, args ...string) (cancel context.CancelFunc, done <-chan int) {
	ctx, cancel := context.WithCancel(context.Background())
	code, finished := make(chan int, 1), make(chan struct{})
	args = append(args, "--repo", e.repo)
	go func() {
		defer close(finished)
		code <- a.runAndAutoUpdate(ctx, args)
	}()
	e.t.Cleanup(func() {
		w.free()
		cancel()
		select {
		case <-finished:
		case <-time.After(20 * time.Second):
			e.t.Error("the runner did not end")
		}
	})
	return cancel, code
}

func (e *deliverEnv) app(stdout, stderr io.Writer) *app {
	a := &app{stdout: stdout, stderr: stderr, cwd: e.repo, now: tick(),
		getenv:  func(k string) string { return e.env[k] },
		autoRun: func(context.Context, selfupdate.AutoOptions) {}}
	a.store = a.openStore
	return a
}

func (e *deliverEnv) leaseFile(hook string) string {
	return filepath.Join(filepath.Dir(e.statePath()), hook+".lease")
}

func (e *deliverEnv) leaseGone(hook string) bool {
	_, err := os.Stat(e.leaseFile(hook))
	return os.IsNotExist(err)
}

func fastBeat(t *testing.T) {
	t.Helper()
	old := leaseTouchEvery
	leaseTouchEvery = 5 * time.Millisecond
	t.Cleanup(func() { leaseTouchEvery = old })
}

// blockedRunner starts --follow on two hooks: a logs a failed attempt to the
// blocked stderr while b's program runs, and b's program ends after that.
func blockedRunner(t *testing.T) (e *deliverEnv, task string, w *blockedWriter) {
	t.Helper()
	fastBeat(t)
	e = newDeliverEnv(t, twoHooks)
	task = e.newTask("t")
	e.note(task)
	e.note(task)
	w = newBlockedWriter()
	bRunning := make(chan struct{})
	var aOnce, bOnce sync.Once
	e.fake.fn = func(c call) error {
		var err error
		if hookNameOf(c) == "a" {
			aOnce.Do(func() {
				select {
				case <-bRunning:
				case <-time.After(10 * time.Second):
				}
				err = errors.New("boom")
			})
			return err
		}
		bOnce.Do(func() {
			close(bRunning)
			select {
			case <-w.entered:
			case <-time.After(10 * time.Second):
			}
		})
		return nil
	}
	e.start(w, e.app(io.Discard, w), "hooks", "deliver", "--follow")
	await(t, w.entered, "the failed attempt to be logged")
	return e, task, w
}

// AC1 (task 149)
func TestBlockedStderrBeatsAndDeliveriesGoOn(t *testing.T) {
	e, task, _ := blockedRunner(t)
	// Three events each, and a's retried one.
	waitFor(t, 5*time.Second, func() bool { return e.callsBy("a") >= 4 && e.callsBy("b") >= 3 }, "both hooks to deliver")
	dir := filepath.Dir(e.statePath())
	for _, hook := range []string{"a", "b"} {
		first, _, err := hookstate.Beat(dir, hook)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, 5*time.Second, func() bool {
			beat, _, _ := hookstate.Beat(dir, hook)
			return beat.After(first)
		}, "the heartbeat of "+hook)
	}
	e.note(task)
	waitFor(t, 5*time.Second, func() bool { return e.callsBy("a") >= 5 && e.callsBy("b") >= 4 }, "the new event")
}

// AC2 (task 149)
func TestBlockedStderrHoldsNoLock(t *testing.T) {
	e, _, w := blockedRunner(t)
	time.Sleep(500 * time.Millisecond) // b's program has ended; let it save
	var status, skip, second result
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		status = e.rig("hooks", "status")
		skip = e.rig("hooks", "skip", "b", "nope")
		second = e.deliver(context.Background())
	}()
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		w.free() // frees the locks, so the commands return
		<-returned
		t.Fatal("status, skip or a second runner hangs")
	}
	if status.code != 0 || skip.code != 1 || second.code != 0 {
		t.Fatalf("status %+v, skip %+v, deliver %+v", status, skip, second)
	}
}

// AC3 (task 149)
func TestBlockedStderrCancelEndsRun(t *testing.T) {
	for _, mode := range []string{"follow", "oneshot"} {
		t.Run(mode, func(t *testing.T) {
			e := newDeliverEnv(t, fromStart(queuedHook))
			e.newTask("a")
			w := newBlockedWriter()
			var once sync.Once
			e.fake.fn = func(call) error {
				var err error
				once.Do(func() { err = errors.New("boom") })
				return err
			}
			args := []string{"hooks", "deliver"}
			if mode == "follow" {
				args = append(args, "--follow")
			}
			cancel, done := e.start(w, e.app(io.Discard, w), args...)
			await(t, w.entered, "the failed attempt to be logged")
			if mode == "oneshot" {
				// The pass is over and only output is left.
				waitFor(t, 5*time.Second, func() bool { return len(e.fake.events()) == 2 && e.leaseGone("q") }, "the pass to end")
				select {
				case code := <-done:
					t.Fatalf("returned %d with output unwritten", code)
				case <-time.After(300 * time.Millisecond):
				}
			}
			start := time.Now()
			cancel()
			select {
			case code := <-done:
				if code != 0 {
					t.Errorf("exit %d, want 0", code)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("did not return")
			}
			if took := time.Since(start); took < 1500*time.Millisecond {
				t.Errorf("returned after %v, want the 2 seconds", took)
			}
			if !e.leaseGone("q") {
				t.Error("lease remains")
			}
		})
	}
}

// AC4 (task 149)
func TestBlockedStderrOneShotPrintsInOrder(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	e.fake.fn = func(call) error { return errors.New("boom") }
	w := newBlockedWriter()
	_, done := e.start(w, e.app(&w.out, w), "hooks", "deliver", "--json")
	await(t, w.entered, "the first message")
	waitFor(t, 5*time.Second, func() bool {
		return len(e.fake.events()) == deliverAttempts && e.leaseGone("q")
	}, "the leases to be released")
	select {
	case code := <-done:
		t.Fatalf("returned %d with output unwritten", code)
	default:
	}
	w.free()
	select {
	case code := <-done:
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not return")
	}
	lines := strings.Split(strings.TrimSuffix(w.out.String(), "\n"), "\n")
	want := []string{"attempt 1 of 5", "attempt 2 of 5", "attempt 3 of 5", "attempt 4 of 5", "attempt 5 of 5", "parked event", `{"parked":[{`}
	if len(lines) != len(want) {
		t.Fatalf("output %q", lines)
	}
	for i, part := range want {
		if !strings.Contains(lines[i], part) {
			t.Errorf("line %d = %q, want %q", i, lines[i], part)
		}
	}
}

// AC6 (task 149): --follow bounds its queue.
func TestBlockedStderrFollowDropsPastItsLimit(t *testing.T) {
	old := followQueueLimit
	followQueueLimit = 1 // no message fits
	t.Cleanup(func() { followQueueLimit = old })
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	e.fake.fn = func(call) error { return errors.New("boom") }
	w := newBlockedWriter()
	e.start(w, e.app(io.Discard, w), "hooks", "deliver", "--follow")
	waitFor(t, 10*time.Second, func() bool { return len(e.fake.events()) == deliverAttempts }, "the failed attempts")
	w.free()
	waitFor(t, 10*time.Second, func() bool {
		return strings.Contains(w.out.String(), "messages were dropped")
	}, "the dropped line")
}

// goneRunner is hook a's program running until it is ended, while hook b's
// fails and so logs.
type goneRunner struct {
	running chan struct{}
	ended   atomic.Bool
}

func (g *goneRunner) Run(context.Context, []string, []byte) error { panic("queued hooks use RunHook") }

func (g *goneRunner) RunHook(ctx context.Context, _ []string, _ []byte, h workflow.HookRun) error {
	if slices.Contains(h.Env, "RIG_HOOK_NAME=a") {
		close(g.running)
		<-ctx.Done()
		g.ended.Store(true)
		return ctx.Err()
	}
	select {
	case <-g.running:
	case <-ctx.Done():
	}
	return errors.New("boom")
}

// AC12 (task 149): a pipe with no reader gives each system's real error.
func TestReaderGoneEndsRun(t *testing.T) {
	for _, mode := range []string{"follow", "oneshot"} {
		t.Run(mode, func(t *testing.T) {
			e := newDeliverEnv(t, twoHooks)
			e.newTask("t")
			g := &goneRunner{running: make(chan struct{})}
			deliverRunner = func(string) workflow.Runner { return g }
			deliverSleep = func(ctx context.Context, _ time.Duration) bool {
				select {
				case <-ctx.Done():
					return false
				case <-time.After(10 * time.Second):
					return true
				}
			}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = w.Close() })
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			args := []string{"hooks", "deliver"}
			if mode == "follow" {
				args = append(args, "--follow")
			}
			_, done := e.start(newBlockedWriter(), e.app(io.Discard, w), args...)
			select {
			case code := <-done:
				if code != 0 {
					t.Errorf("exit %d, want 0", code)
				}
			case <-time.After(8 * time.Second):
				t.Fatal("the run did not end")
			}
			if !g.ended.Load() || !e.leaseGone("a") || !e.leaseGone("b") {
				t.Fatalf("program ended %v, lease a gone %v, b gone %v", g.ended.Load(), e.leaseGone("a"), e.leaseGone("b"))
			}
			deliverRunner = func(string) workflow.Runner { return e.fake }
			e.pass()
			if e.callsBy("a") == 0 {
				t.Fatal("the next runner did not deliver a's event")
			}
		})
	}
}

// errWriter fails every write with err.
type errWriter struct {
	err   error
	calls atomic.Int32
}

func (w *errWriter) Write([]byte) (int, error) {
	w.calls.Add(1)
	return 0, w.err
}

// AC12 (task 149)
func TestReaderGoneNotForOtherWriteErrors(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	e.newTask("a")
	var once sync.Once
	e.fake.fn = func(call) error {
		var err error
		once.Do(func() { err = errors.New("boom") })
		return err
	}
	w := &errWriter{err: &os.PathError{Op: "write", Path: "log", Err: syscall.ENOSPC}}
	cancel, done := e.start(newBlockedWriter(), e.app(io.Discard, w), "hooks", "deliver", "--follow")
	waitFor(t, 10*time.Second, func() bool { return w.calls.Load() > 0 && len(e.fake.events()) == 2 }, "the retry")
	select {
	case code := <-done:
		t.Fatalf("the run ended with %d", code)
	case <-time.After(1500 * time.Millisecond):
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// AC12 (task 149)
func TestReaderGoneProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGPIPE")
	}
	bin := filepath.Join(t.TempDir(), "rig")
	if b, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	for _, mode := range []string{"follow", "oneshot"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			pidFile, fail := filepath.Join(dir, "pids"), filepath.Join(dir, "fail")
			// a hangs on its first run; b fails once the reader is gone.
			hang, _ := json.Marshal([]string{"sh", "-c", `[ -e "$1" ] && exit 0; sleep 60 & echo "$$ $!" > "$1.tmp"; mv "$1.tmp" "$1"; wait`, "sh", pidFile})
			failing, _ := json.Marshal([]string{"sh", "-c", `i=0; while [ ! -e "$1" ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done; exit 1`, "sh", fail})
			hooks := `{"name":"a","mode":"queued","from":"start","on":"kind:*","run":` + string(hang) + `},` +
				`{"name":"b","mode":"queued","from":"start","on":"kind:*","run":` + string(failing) + `}`
			e := newHookEnv(t, func(string, string) string { return hooks })
			e.newTask("t")
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()
			args := []string{"hooks", "deliver", "--repo", e.repo}
			if mode == "follow" {
				args = append(args, "--follow")
			}
			cmd := exec.CommandContext(context.Background(), bin, args...)
			cmd.Env = append(os.Environ(), "RIG_WORKFLOW="+e.env["RIG_WORKFLOW"], "RIG_ACTOR=tester", "HOME="+e.env["HOME"])
			cmd.Stderr = w
			err = cmd.Start()
			_ = w.Close()
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			var pids []int
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				for _, pid := range pids {
					if running(pid) {
						if p, err := os.FindProcess(pid); err == nil {
							_ = p.Kill()
						}
					}
				}
			})
			waitFor(t, 20*time.Second, func() bool {
				b, err := os.ReadFile(pidFile)
				if err != nil {
					return false
				}
				for _, f := range strings.Fields(string(b)) {
					n, err := strconv.Atoi(f)
					if err != nil {
						return false
					}
					pids = append(pids, n)
				}
				return true
			}, "the hook to start")
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(fail, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("runner exit: %v", err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("the runner did not exit")
			}
			for _, pid := range pids {
				waitFor(t, 5*time.Second, func() bool { return !running(pid) }, "the hook and its child to end")
			}
			hooksDir := filepath.Join(e.repo, ".git", "rig", "hooks", "hk")
			if _, err := os.Stat(filepath.Join(hooksDir, "a.lease")); !os.IsNotExist(err) {
				t.Errorf("lease file remains: %v", err)
			}
			statePath := hookstate.Path(filepath.Join(e.repo, ".git"), "hk", "a")
			if st, err := hookstate.Load(statePath); err != nil || (st != nil && st.Cursor != nil && len(st.Cursor.Logs) != 0) {
				t.Fatalf("event was marked delivered: %+v %v", st, err)
			}
			if r := e.rig("hooks", "deliver"); r.code > 1 {
				t.Fatalf("next runner: %+v", r)
			}
			if st, err := hookstate.Load(statePath); err != nil || st == nil || st.Cursor == nil || len(st.Cursor.Logs) == 0 {
				t.Fatalf("the next runner did not deliver: %+v %v", st, err)
			}
		})
	}
}
