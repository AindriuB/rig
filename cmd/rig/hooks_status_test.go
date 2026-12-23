package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/hookstate"
	"github.com/AindriuB/rig/internal/proc"
)

// parkedEnv is a repository with two tasks, each with one parked event (its
// first note), and the second note of each held back behind it.
type parkedEnv struct {
	*deliverEnv
	a, b       string
	idsA, idsB []string
}

func newParkedEnv(t *testing.T) *parkedEnv {
	t.Helper()
	e := &parkedEnv{deliverEnv: newDeliverEnv(t, fromStart(queuedHook))}
	e.a, e.b = e.newTask("a"), e.newTask("b")
	e.note(e.a)
	e.note(e.a)
	e.note(e.b)
	e.note(e.b)
	e.idsA, e.idsB = e.ids(e.a), e.ids(e.b)
	bad := map[string]bool{e.idsA[1]: true, e.idsB[1]: true}
	e.fake.fn = func(c call) error {
		if bad[c.event] {
			return errors.New("boom")
		}
		return nil
	}
	e.pass()
	e.fake.fn = nil
	e.fake.reset()
	return e
}

// seq is the delivered events that belong to ids, in delivery order.
func (e *parkedEnv) seq(ids []string) []string {
	in := map[string]bool{}
	for _, id := range ids {
		in[id] = true
	}
	var out []string
	for _, id := range e.fake.events() {
		if in[id] {
			out = append(out, id)
		}
	}
	return out
}

// AC1
func TestHooksStatusListsParkedOnTwoTasks(t *testing.T) {
	e := newParkedEnv(t)
	r := e.mustRig("hooks", "status", "--json")
	var got struct {
		Hooks []struct {
			Name, Runner string
			Started      bool
			Parked       []struct {
				Task, Event, Reason string
				Attempts            int
			}
		}
	}
	if err := json.Unmarshal([]byte(r.out), &got); err != nil {
		t.Fatalf("%v: %s", err, r.out)
	}
	if len(got.Hooks) != 1 || got.Hooks[0].Name != "q" || got.Hooks[0].Runner != "none" || !got.Hooks[0].Started {
		t.Fatalf("status = %s", r.out)
	}
	seen := map[string]string{}
	for _, p := range got.Hooks[0].Parked {
		if p.Attempts != 5 || !strings.Contains(p.Reason, "boom") {
			t.Errorf("parked %+v", p)
		}
		seen[p.Task] = p.Event
	}
	if len(got.Hooks[0].Parked) != 2 || seen["a"] != e.idsA[1] || seen["b"] != e.idsB[1] {
		t.Fatalf("parked = %+v", got.Hooks[0].Parked)
	}
	if r := e.mustRig("hooks", "status"); !strings.Contains(r.out, "a  "+e.idsA[1]) || !strings.Contains(r.out, "runner none") {
		t.Fatalf("text status = %q", r.out)
	}
}

// AC2
func TestHooksRetryDeliversParkedThenLater(t *testing.T) {
	e := newParkedEnv(t)
	e.mustRig("hooks", "retry", "q")
	st, err := hookstate.Load(e.statePath())
	if err != nil || len(st.Parked) != 0 {
		t.Fatalf("still parked: %v %+v", err, st)
	}
	e.pass()
	if got := e.seq(e.idsA); !eq(got, e.idsA[1:]) {
		t.Fatalf("a delivered %v, want %v", got, e.idsA[1:])
	}
	if got := e.seq(e.idsB); !eq(got, e.idsB[1:]) {
		t.Fatalf("b delivered %v, want %v", got, e.idsB[1:])
	}
}

// AC2: attempts start over, so one failure does not park again at once.
func TestHooksRetryResetsAttempts(t *testing.T) {
	e := newParkedEnv(t)
	e.mustRig("hooks", "retry", "q")
	n := 0
	e.fake.fn = func(c call) error {
		if c.event == e.idsA[1] && n < 4 {
			n++
			return errors.New("again")
		}
		return nil
	}
	e.pass()
	if got := e.seq(e.idsA); len(got) != 6 || got[4] != e.idsA[1] || got[5] != e.idsA[2] {
		t.Fatalf("a delivered %v", got)
	}
}

// AC3
func TestHooksSkipAdvancesCursor(t *testing.T) {
	e := newParkedEnv(t)
	e.mustRig("hooks", "skip", "q", e.idsA[1])
	e.pass()
	got := e.fake.events()
	if !eq(got, e.idsA[2:]) {
		t.Fatalf("delivered %v, want %v", got, e.idsA[2:])
	}
	e.fake.reset()
	e.pass()
	if got := e.fake.events(); len(got) != 0 {
		t.Fatalf("second pass delivered %v", got)
	}
	st, _ := hookstate.Load(e.statePath())
	if len(st.Parked) != 1 {
		t.Fatalf("parked = %+v", st.Parked)
	}
}

// AC3: the first event parks before any cursor is saved; skip still works.
func TestHooksSkipFirstEventNoCursor(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	e.note(a)
	e.note(a)
	ids := e.ids(a)
	e.fake.fn = func(c call) error {
		if c.event == ids[0] {
			return errors.New("boom")
		}
		return nil
	}
	e.pass()
	e.fake.fn = nil
	e.fake.reset()
	e.mustRig("hooks", "skip", "q", ids[0])
	e.pass()
	if got := e.fake.events(); !eq(got, ids[1:]) {
		t.Fatalf("delivered %v, want %v", got, ids[1:])
	}
}

// AC3: skipping the last event of a log moves past it too.
func TestHooksSkipLastEventOfLog(t *testing.T) {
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
	e.pass()
	e.fake.fn = nil
	e.fake.reset()
	e.mustRig("hooks", "skip", "q", ids[1])
	e.pass()
	e.note(a)
	e.pass()
	if got := e.fake.events(); len(got) != 1 || got[0] != e.ids(a)[2] {
		t.Fatalf("delivered %v", got)
	}
}

// Skip must judge a lease from another machine by its heartbeat, not its pid.
func TestAuditC4SkipRefusesAnotherMachinesLease(t *testing.T) {
	e := newParkedEnv(t)
	e.foreignLease(t, 10*time.Second, 1)
	r := e.rig("hooks", "skip", "q", e.idsA[1])
	if r.code != 1 || !strings.Contains(r.errOut, "stop that runner first") {
		t.Fatalf("skip = %+v", r)
	}
}

// AC14: a dead holder; the event written during the wait is not lost.
func TestAuditC4WatchSkipWaitsThenSkips(t *testing.T) {
	e := newParkedEnv(t)
	e.foreignLease(t, time.Hour, 1)
	elapsed := simLooks(t, 1, func(at time.Duration) {
		if at == 20*time.Second {
			e.note(e.a)
		}
	})
	r := e.mustRig("hooks", "skip", "q", e.idsA[1])
	if elapsed() != hookstate.WatchFor || strings.Count(r.errOut, "watching") != 1 {
		t.Fatalf("skipped after %v: %+v", elapsed(), r)
	}
	e.pass()
	if got, want := e.fake.events(), e.ids(e.a)[2:]; len(want) != 2 || !eq(got, want) {
		t.Fatalf("delivered %v, want %v", got, want)
	}
}

// AC14
func TestAuditC4WatchSkipRefusesWhenLeaseChanges(t *testing.T) {
	e := newParkedEnv(t)
	e.foreignLease(t, time.Hour, 1)
	before, _ := os.ReadFile(e.statePath())
	elapsed := simLooks(t, 1, func(at time.Duration) {
		if at == 20*time.Second {
			e.foreignLease(t, 30*time.Minute, 1)
		}
	})
	r := e.rig("hooks", "skip", "q", e.idsA[1])
	if r.code != 1 || !strings.Contains(r.errOut, "stop that runner first") || elapsed() != 20*time.Second {
		t.Fatalf("after %v: %+v", elapsed(), r)
	}
	e.assertNoWrite(before)
}

// AC14: the holder delivers the parked event and stops during the wait, so
// the state read before it is out of date.
func TestAuditC4WatchSkipReadsStateAfterTheWait(t *testing.T) {
	e := newParkedEnv(t)
	e.foreignLease(t, time.Hour, 1)
	var before []byte
	simLooks(t, 1, func(at time.Duration) {
		if at != 20*time.Second {
			return
		}
		if err := os.Remove(filepath.Join(filepath.Dir(e.statePath()), "q.lease")); err != nil {
			t.Error(err)
		}
		e.mustRig("hooks", "retry", "q")
		e.pass()
		before, _ = os.ReadFile(e.statePath())
	})
	r := e.rig("hooks", "skip", "q", e.idsA[1])
	if r.code != 1 || !strings.Contains(r.errOut, "is not parked for hook q") {
		t.Fatalf("%+v", r)
	}
	e.assertNoWrite(before)
}

// AC14: an interrupted wait skips nothing and says so.
func TestAuditC4WatchSkipInterrupted(t *testing.T) {
	e := newParkedEnv(t)
	e.foreignLease(t, time.Hour, 1)
	before, _ := os.ReadFile(e.statePath())
	ctx, cancel := context.WithCancel(context.Background())
	simLooks(t, 1, func(time.Duration) { cancel() })
	var errOut bytes.Buffer
	a := &app{stdout: io.Discard, stderr: &errOut, cwd: e.repo, now: tick(), getenv: func(k string) string { return e.env[k] }}
	a.store = a.openStore
	if code := a.run(ctx, []string{"hooks", "skip", "q", e.idsA[1], "--repo", e.repo}); code != 2 || e.leaseToken() != "x" {
		t.Fatalf("exit %d, lease %q: %s", code, e.leaseToken(), errOut.String())
	}
	e.assertNoWrite(before)
}

// AC3 / the runner race: skip refuses while a live runner holds the lease.
func TestHooksSkipRefusesLiveRunner(t *testing.T) {
	e := newParkedEnv(t)
	l, err := hookstate.Acquire(filepath.Dir(e.statePath()), "q")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	before, _ := hookstate.Load(e.statePath())
	r := e.rig("hooks", "skip", "q", e.idsA[1])
	after, _ := hookstate.Load(e.statePath())
	if r.code != 1 || !strings.Contains(r.errOut, "runner") ||
		!strings.Contains(r.errOut, "pid "+strconv.Itoa(os.Getpid())) {
		t.Fatalf("skip = %+v", r)
	}
	b1, _ := json.Marshal(before)
	b2, _ := json.Marshal(after)
	if string(b1) != string(b2) {
		t.Fatalf("state changed:\n%s\n%s", b1, b2)
	}
}

// AC4
func TestHooksRetrySkipRefusals(t *testing.T) {
	e := newParkedEnv(t)
	before, _ := json.Marshal(mustLoad(t, e.statePath()))
	for _, args := range [][]string{
		{"hooks", "retry", "nope"},
		{"hooks", "skip", "nope", e.idsA[1]},
		{"hooks", "skip", "q", e.idsA[0]},
	} {
		r := e.rig(args...)
		if r.code != 1 || strings.Count(strings.TrimSpace(r.errOut), "\n") != 0 {
			t.Errorf("%v = %+v", args, r)
		}
	}
	for _, args := range [][]string{{"hooks", "retry"}, {"hooks", "skip", "q"}, {"hooks", "status", "x"}} {
		if r := e.rig(args...); r.code != 2 || !strings.Contains(r.errOut, "usage: rig hooks") {
			t.Errorf("%v = %+v", args, r)
		}
	}
	after, _ := json.Marshal(mustLoad(t, e.statePath()))
	if string(before) != string(after) {
		t.Fatalf("state changed:\n%s\n%s", before, after)
	}
}

func mustLoad(t *testing.T, path string) *hookstate.State {
	t.Helper()
	s, err := hookstate.Load(path)
	if err != nil || s == nil {
		t.Fatalf("load %s: %v", path, err)
	}
	return s
}

const noRunnerWarning = "queued hook q has undelivered events and no runner"

// AC5
func TestHooksWarnsOnceWithNoRunner(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	r := e.mustRig("task", "move", a, "stopped", "--reason", "r")
	if n := strings.Count(r.errOut, noRunnerWarning); n != 1 {
		t.Fatalf("%d warnings, want 1: %q", n, r.errOut)
	}
	if !strings.Contains(r.errOut, "rig task move: warning: ") || !strings.Contains(r.errOut, "rig hooks deliver --follow") {
		t.Fatalf("stderr = %q", r.errOut)
	}
	l, err := hookstate.Acquire(filepath.Dir(e.statePath()), "q")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	if err := l.Touch(); err != nil {
		t.Fatal(err)
	}
	r = e.mustRig("task", "move", a, "open")
	if strings.Contains(r.errOut, "no runner") {
		t.Fatalf("warned with a live runner: %q", r.errOut)
	}
}

const notStartedWarning = "rig task move: warning: queued hook q has not started and no runner, so these events will not be delivered; a runner started now begins at the newest events"

// AC1
func TestHooksWarnsNotStartedForNeverRunHook(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	a := e.newTask("a")
	r := e.mustRig("task", "move", a, "stopped", "--reason", "r")
	if n := strings.Count(r.errOut, notStartedWarning); n != 1 {
		t.Fatalf("%d not-started lines, want 1: %q", n, r.errOut)
	}
	if strings.Contains(r.errOut, "undelivered") {
		t.Fatalf("said undelivered: %q", r.errOut)
	}
}

// AC2
func TestHooksKeepsUndeliveredLineWhenEventsWillBeDelivered(t *testing.T) {
	for name, setup := range map[string]func(e *deliverEnv){
		"from start": func(_ *deliverEnv) {},
		"saved cursor": func(e *deliverEnv) {
			e.pass()
		},
	} {
		t.Run(name, func(t *testing.T) {
			hook := queuedHook
			if name == "from start" {
				hook = fromStart(queuedHook)
			}
			e := newDeliverEnv(t, hook)
			a := e.newTask("a")
			setup(e)
			r := e.mustRig("task", "move", a, "stopped", "--reason", "r")
			if n := strings.Count(r.errOut, noRunnerWarning); n != 1 || strings.Contains(r.errOut, "has not started") {
				t.Fatalf("stderr = %q", r.errOut)
			}
		})
	}
}

// setLeaseBeat rewrites the lease's beat and leaves every other field exactly
// as written. It decodes into hookstate.Holder, not a map, so the 64-bit start
// stays an integer (a float64 would round a Windows FILETIME).
func setLeaseBeat(t *testing.T, path string, beat time.Time) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var h hookstate.Holder
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatal(err)
	}
	h.Beat = beat
	if b, err = json.Marshal(h); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHooksSetLeaseBeatKeepsStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.lease")
	const start = uint64(1<<60 + 1)
	b, err := json.Marshal(hookstate.Holder{PID: 7, Start: start, Token: "tok", Beat: time.Unix(1, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	beat := time.Unix(1000, 0).UTC()
	setLeaseBeat(t, path, beat)
	if b, err = os.ReadFile(path); err != nil {
		t.Fatal(err)
	}
	var got hookstate.Holder
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Start != start || !got.Beat.Equal(beat) || got.PID != 7 || got.Token != "tok" {
		t.Fatalf("lease = %+v", got)
	}
}

// AC3
func TestHooksWarnsOnStaleHeartbeat(t *testing.T) {
	for _, tc := range []struct {
		age  time.Duration
		warn bool
	}{{3 * time.Minute, true}, {10 * time.Second, false}} {
		e := newDeliverEnv(t, fromStart(queuedHook))
		a := e.newTask("a")
		dir := filepath.Dir(e.statePath())
		l, err := hookstate.Acquire(dir, "q")
		if err != nil {
			t.Fatal(err)
		}
		lease := filepath.Join(dir, "q.lease")
		setLeaseBeat(t, lease, time.Now().UTC().Add(-tc.age))
		r := e.mustRig("task", "move", a, "stopped", "--reason", "r")
		_ = l.Release()
		if got := strings.Contains(r.errOut, "no runner"); got != tc.warn {
			t.Fatalf("beat %v old: warned = %v, stderr %q", tc.age, got, r.errOut)
		}
	}
}

// AC4, AC5
func TestHooksStatusStartedWithParkedAndNoCursor(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	started := func() (bool, string) {
		var got struct{ Hooks []struct{ Started bool } }
		r := e.mustRig("hooks", "status", "--json")
		if err := json.Unmarshal([]byte(r.out), &got); err != nil || len(got.Hooks) != 1 {
			t.Fatalf("%v: %s", err, r.out)
		}
		return got.Hooks[0].Started, e.mustRig("hooks", "status").out
	}
	if s, _ := started(); s {
		t.Fatal("hook with no state file reports started")
	}
	err := hookstate.Update(e.statePath(), func(s *hookstate.State) error {
		s.Parked = map[string]map[string]hookstate.Parked{"": {"ev1": {Attempts: 5, Reason: "boom"}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s, text := started()
	if !s || !strings.Contains(text, ", started,") {
		t.Fatalf("started = %v, text %q", s, text)
	}
}

// AC6
func TestHooksNoWarningWhenNothingMatches(t *testing.T) {
	e := newDeliverEnv(t, `{"name":"q","mode":"queued","on":"kind:count","run":["hook-prog"]}`)
	a := e.newTask("a")
	r := e.mustRig("note", "add", a, "--kind", "decision", "--text", "t")
	if strings.Contains(r.errOut, "no runner") {
		t.Fatalf("warned: %q", r.errOut)
	}
}

type pendingJSON struct {
	Hooks []struct {
		Started bool
		Pending struct {
			Count  int
			Oldest string
		}
	}
}

func (e *deliverEnv) pending(t *testing.T) (pendingJSON, string) {
	t.Helper()
	var got pendingJSON
	r := e.mustRig("hooks", "status", "--json")
	if err := json.Unmarshal([]byte(r.out), &got); err != nil || len(got.Hooks) != 1 {
		t.Fatalf("%v: %s", err, r.out)
	}
	return got, r.out
}

// AC1
func TestHooksStatusPendingCountsUnparkedAfterCursor(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	e.note(a)
	e.pass()
	before := len(e.ids(a))
	e.note(a)
	e.note(a)
	e.note(a)
	ids := e.ids(a)[before:]
	e.fake.fn = func(c call) error {
		if c.event == ids[0] {
			return errors.New("boom")
		}
		return nil
	}
	e.pass()
	got, raw := e.pending(t)
	if got.Hooks[0].Pending.Count != 2 {
		t.Fatalf("status = %s", raw)
	}
	var want time.Time
	for _, ev := range e.events(a) {
		if ev.ID == ids[1] {
			want = ev.Time
		}
	}
	at, err := time.Parse(time.RFC3339, got.Hooks[0].Pending.Oldest)
	if err != nil || !at.Equal(want.Truncate(time.Second)) {
		t.Fatalf("oldest %q, want %v (%v)", got.Hooks[0].Pending.Oldest, want, err)
	}
	text := e.mustRig("hooks", "status").out
	if !strings.Contains(text, ", 1 parked, 2 pending (oldest "+want.Format(time.RFC3339)+")") {
		t.Fatalf("text = %q", text)
	}
}

// AC2
func TestHooksStatusPendingZero(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a := e.newTask("a")
	e.note(a)
	e.pass()
	got, raw := e.pending(t)
	if got.Hooks[0].Pending.Count != 0 || !strings.Contains(raw, `"pending":{"count":0}`) {
		t.Fatalf("status = %s", raw)
	}
	if text := e.mustRig("hooks", "status").out; !strings.Contains(text, ", 0 pending\n") {
		t.Fatalf("text = %q", text)
	}
}

// AC3
func TestHooksStatusPendingWithNoCursor(t *testing.T) {
	for _, tc := range []struct {
		hook string
		want int
	}{{fromStart(queuedHook), 2}, {queuedHook, 0}} {
		e := newDeliverEnv(t, tc.hook)
		a := e.newTask("a")
		e.note(a)
		e.note(a)
		got, raw := e.pending(t)
		if got.Hooks[0].Pending.Count < tc.want || (tc.want == 0 && got.Hooks[0].Pending.Count != 0) {
			t.Fatalf("%s: status = %s", tc.hook, raw)
		}
	}
}

// AC5 (f-w34n)
func TestHooksSkipFromNowDoesNotReplayHistory(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	a, b := e.newTask("a"), e.newTask("b")
	e.note(b)
	e.note(b)
	e.note(a)
	idsA := e.ids(a)
	if err := hookstate.Update(e.statePath(), func(s *hookstate.State) error {
		s.Parked = map[string]map[string]hookstate.Parked{idsA[0]: {idsA[len(idsA)-1]: {Attempts: 5, Reason: "boom"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.mustRig("hooks", "skip", "q", idsA[len(idsA)-1])
	e.pass()
	if got := e.fake.events(); len(got) != 0 {
		t.Fatalf("delivered %v after skip, want none", got)
	}
}

// AC8 (f-t6rm)
func TestHooksSkipFromNowLaterEventsFollow(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	a := e.newTask("a")
	e.note(a)
	ids := e.ids(a)
	parked := ids[len(ids)-1]
	e.note(a)
	e.note(a)
	if err := hookstate.Update(e.statePath(), func(s *hookstate.State) error {
		s.Parked = map[string]map[string]hookstate.Parked{ids[0]: {parked: {Attempts: 5, Reason: "boom"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.mustRig("hooks", "skip", "q", parked)
	e.pass()
	if got := e.fake.events(); len(got) != 2 {
		t.Fatalf("delivered %v after skip, want the 2 later events", got)
	}
}

// parkAt parks event id (index i of the task's events) under the task's key.
func (e *deliverEnv) parkAt(t *testing.T, task string, i int) (key, id string) {
	t.Helper()
	ids := e.ids(task)
	key, id = ids[0], ids[i]
	if err := hookstate.Update(e.statePath(), func(s *hookstate.State) error {
		if s.Parked == nil {
			s.Parked = map[string]map[string]hookstate.Parked{}
		}
		if s.Parked[key] == nil {
			s.Parked[key] = map[string]hookstate.Parked{}
		}
		s.Parked[key][id] = hookstate.Parked{Attempts: 5, Reason: "boom"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return key, id
}

func sorted(s []string) []string {
	s = append([]string(nil), s...)
	sort.Strings(s)
	return s
}

// twoParked is a hook with no cursor and tasks a and b, each with a parked
// note followed by one later note. It returns the parked and later ids.
func twoParked(t *testing.T, hook string) (e *deliverEnv, parked, later [2]string) {
	t.Helper()
	e = newDeliverEnv(t, hook)
	names := [2]string{e.newTask("a"), e.newTask("b")}
	for _, n := range names {
		e.note(n)
	}
	for i, n := range names {
		_, parked[i] = e.parkAt(t, n, 1)
	}
	for _, n := range names {
		e.note(n)
	}
	for i, n := range names {
		ids := e.ids(n)
		later[i] = ids[len(ids)-1]
	}
	return e, parked, later
}

func (e *deliverEnv) statusLists(t *testing.T, id string) bool {
	t.Helper()
	return strings.Contains(e.mustRig("hooks", "status").out, id)
}

func skipTwoParked(t *testing.T, first, second int) {
	t.Helper()
	e, parked, later := twoParked(t, queuedHook)
	e.mustRig("hooks", "skip", "q", parked[first])
	if !e.statusLists(t, parked[second]) {
		t.Fatal("status no longer lists the other parked event")
	}
	e.mustRig("hooks", "skip", "q", parked[second])
	e.pass()
	if got := e.fake.events(); !eq(sorted(got), sorted(later[:])) {
		t.Fatalf("delivered %v, want %v", got, later)
	}
}

// AC9 (T1)
func TestHooksSkipFromNowTwoParkedAFirst(t *testing.T) { skipTwoParked(t, 0, 1) }

// AC10 (T2)
func TestHooksSkipFromNowTwoParkedBFirst(t *testing.T) { skipTwoParked(t, 1, 0) }

// AC11 (T3)
func TestHooksSkipFromNowHoldsOtherParkedLogBack(t *testing.T) {
	e, parked, later := twoParked(t, queuedHook)
	e.mustRig("hooks", "skip", "q", parked[0])
	e.pass()
	if got := e.fake.events(); !eq(got, []string{later[0]}) {
		t.Fatalf("delivered %v, want only %v", got, later[0])
	}
	e.fake.reset()
	e.mustRig("hooks", "skip", "q", parked[1])
	e.pass()
	if got := e.fake.events(); !eq(got, []string{later[1]}) {
		t.Fatalf("delivered %v, want only %v", got, later[1])
	}
}

// AC12 (T4)
func TestHooksSkipFromNowMidLogParkedNeverReplaysEarlier(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	a, b := e.newTask("a"), e.newTask("b")
	e.note(a)
	e.note(b)
	e.note(b)
	e.note(b)
	_, pa := e.parkAt(t, a, 1)
	_, pb := e.parkAt(t, b, 2)
	idsB := e.ids(b)
	e.mustRig("hooks", "skip", "q", pa)
	e.mustRig("hooks", "skip", "q", pb)
	e.pass()
	if got := e.fake.events(); !eq(got, []string{idsB[3]}) {
		t.Fatalf("delivered %v, want only %v", got, idsB[3])
	}
}

// AC13 (T5)
func TestHooksSkipFromStartTwoParkedFirstEvents(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	a, b := e.newTask("a"), e.newTask("b")
	e.note(a)
	e.note(b)
	_, pa := e.parkAt(t, a, 0)
	_, pb := e.parkAt(t, b, 0)
	e.mustRig("hooks", "skip", "q", pa)
	e.mustRig("hooks", "skip", "q", pb)
	e.pass()
	want := slices.Concat(e.ids(a)[1:], e.ids(b)[1:])
	if got := e.fake.events(); !eq(sorted(got), sorted(want)) {
		t.Fatalf("delivered %v, want %v", got, want)
	}
}

// firstParked is a from: now hook with no cursor, tasks a and b whose first
// events are parked, and one later note each. It returns the task names.
func firstParked(t *testing.T) (e *deliverEnv, a, b string) {
	t.Helper()
	e = newDeliverEnv(t, queuedHook)
	a, b = e.newTask("a"), e.newTask("b")
	e.parkAt(t, a, 0)
	e.parkAt(t, b, 0)
	e.note(a)
	e.note(b)
	return e, a, b
}

// AC1 (task 83)
func TestDeliverFromNowFirstPassKeepsParkedEvents(t *testing.T) {
	e, a, b := firstParked(t)
	e.pass()
	if got := e.fake.events(); len(got) != 0 {
		t.Fatalf("first pass delivered %v, want none", got)
	}
	e.mustRig("hooks", "retry", "q")
	e.pass()
	want := slices.Concat(e.ids(a), e.ids(b))
	if got := e.fake.events(); !eq(sorted(got), sorted(want)) {
		t.Fatalf("delivered %v, want %v", got, want)
	}
}

// AC2 (task 83)
func TestDeliverFromNowFirstPassSkipsUnparkedTask(t *testing.T) {
	e, a, b := firstParked(t)
	c := e.newTask("c")
	e.note(c)
	e.pass()
	e.mustRig("hooks", "retry", "q")
	e.pass()
	want := slices.Concat(e.ids(a), e.ids(b))
	got := e.fake.events()
	if !eq(sorted(got), sorted(want)) {
		t.Fatalf("delivered %v, want %v", got, want)
	}
	for _, id := range e.ids(c) {
		if slices.Contains(got, id) {
			t.Fatalf("delivered event %s of c", id)
		}
	}
}

// AC4 (task 83)
func TestHooksStatusPendingFromNowCountsAfterParked(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	a, b := e.newTask("a"), e.newTask("b")
	e.note(b)
	e.parkAt(t, a, 0)
	e.note(a)
	e.note(a)
	got, raw := e.pending(t)
	if got.Hooks[0].Pending.Count != 2 {
		t.Fatalf("status = %s", raw)
	}
	var want time.Time
	for _, ev := range e.events(a) {
		if ev.ID == e.ids(a)[1] {
			want = ev.Time
		}
	}
	at, err := time.Parse(time.RFC3339, got.Hooks[0].Pending.Oldest)
	if err != nil || !at.Equal(want.Truncate(time.Second)) {
		t.Fatalf("oldest %q, want %v (%v)", got.Hooks[0].Pending.Oldest, want, err)
	}
	if text := e.mustRig("hooks", "status").out; !strings.Contains(text, ", 1 parked, 2 pending (oldest "+want.Format(time.RFC3339)+")") {
		t.Fatalf("text = %q", text)
	}
}

// AC5 (task 83)
func TestHooksSkipFromNowPassDeliversWhatStatusCounted(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	a, b := e.newTask("a"), e.newTask("b")
	e.note(b)
	_, parked := e.parkAt(t, a, 0)
	e.note(a)
	e.note(a)
	counted, raw := e.pending(t)
	if counted.Hooks[0].Pending.Count != 2 {
		t.Fatalf("status = %s", raw)
	}
	e.mustRig("hooks", "skip", "q", parked)
	e.pass()
	got := e.fake.events()
	if len(got) != counted.Hooks[0].Pending.Count || !eq(sorted(got), sorted(e.ids(a)[1:])) {
		t.Fatalf("delivered %v, status counted %d, want %v", got, counted.Hooks[0].Pending.Count, e.ids(a)[1:])
	}
}

// AC5
func TestAuditC4StatusAndWarningJudgeAnotherMachineByBeat(t *testing.T) {
	for _, tc := range []struct {
		age   time.Duration
		start uint64
		live  bool
	}{{10 * time.Second, 1, true}, {3 * time.Minute, 0, false}} {
		e := newDeliverEnv(t, fromStart(queuedHook))
		a := e.newTask("a")
		if tc.start == 0 { // a stale beat, on a pid that does run here
			s, _, err := proc.StartTime(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			tc.start = s
		}
		e.foreignLease(t, tc.age, tc.start)
		status := e.mustRig("hooks", "status").out
		if got := strings.Contains(status, "runner running"); got != tc.live {
			t.Errorf("beat %v old: status %q", tc.age, status)
		}
		r := e.mustRig("task", "move", a, "stopped", "--reason", "r")
		if got := !strings.Contains(r.errOut, "no runner"); got != tc.live {
			t.Errorf("beat %v old: stderr %q", tc.age, r.errOut)
		}
	}
}

// AC7
func TestAuditC5WriteToAnotherWorkflowsTaskSaysWhy(t *testing.T) {
	for name, hook := range map[string]string{"from start": fromStart(queuedHook), "not started": queuedHook} {
		t.Run(name, func(t *testing.T) {
			e := newDeliverEnv(t, hook)
			e.otherWorkflowTask(t)
			r := e.mustRig("note", "add", "o", "--kind", "decision", "--text", "t")
			const line = "rig note add: warning: queued hook q does not deliver this task, because the task was created under workflow old\n"
			if strings.Count(r.errOut, line) != 1 || strings.Contains(r.errOut, "no runner") {
				t.Fatalf("stderr = %q", r.errOut)
			}
		})
	}
}
