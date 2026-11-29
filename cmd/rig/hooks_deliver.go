package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/AindriuB/rig/internal/hookstate"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/gitref"
	"github.com/AindriuB/rig/internal/workflow"
)

const (
	// deliverAttempts is how many times one event is tried before it is parked.
	deliverAttempts = 5
	// deliverWaitFirst and deliverWaitCap bound the wait between attempts.
	deliverWaitFirst = time.Second
	deliverWaitCap   = 5 * time.Minute
)

// Seams the tests replace.
var (
	// deliverRunner makes the runner queued hooks run through; dir is the
	// repository root.
	deliverRunner = func(dir string) workflow.Runner { return workflow.ProcRunner{Dir: dir} }
	// deliverSleep waits d, or returns false when ctx ends first.
	deliverSleep = func(ctx context.Context, d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	// leaseTouchEvery is how often a held lease's heartbeat is rewritten.
	leaseTouchEvery = 30 * time.Second
	// afterCursorSave runs after a delivered event's cursor save succeeded and
	// before the next event is delivered.
	afterCursorSave = func(_ string) {}
	// onLease sees every lease the runner takes.
	onLease = func(_ string, _ *hookstate.Lease) {}
)

// retryWait is the wait after the n-th failed attempt (n from 1): 1 s,
// doubling, never more than 5 min.
func retryWait(n int) time.Duration {
	d := deliverWaitFirst
	for i := 1; i < n && d < deliverWaitCap; i++ {
		d *= 2
	}
	return min(d, deliverWaitCap)
}

// hooksDeliver runs the workflow's queued hooks: each gets every event it
// matches at least once, in order within a task. One pass, or with --follow
// a pass every second until interrupted.
func (a *app) hooksDeliver(ctx context.Context, args []string) int {
	fs := newFlags()
	repoFlag, follow, asJSON := fs.str("--repo"), fs.boolean("--follow"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) > 0 || (*follow && *asJSON) {
		return a.fail("hooks deliver", "%s", hooksDeliverUsage)
	}
	// The runner's own reads need no hooks, and it never runs inline hooks.
	w, err := a.openWorkPlain(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("hooks deliver", err)
	}
	feeder, ok := w.st.(store.Feeder)
	if !ok {
		return a.fail("hooks deliver", "this store cannot list events across tasks")
	}
	common, err := w.repo.CommonDir(ctx)
	if err != nil {
		return a.fail("hooks deliver", "%v", err)
	}
	root := w.dir
	if wts, err := w.repo.Worktrees(ctx); err == nil && len(wts) > 0 && !wts[0].Bare {
		// git prints forward slashes on Windows; hooks get the native form.
		root = filepath.FromSlash(wts[0].Path)
	}
	d := &deliverer{a: a, wf: w.wf, feeder: feeder, common: common, runner: deliverRunner(root),
		leases: map[string]*hookstate.Lease{}, lost: map[string]bool{}, heldBy: map[string]bool{},
		held: map[string]map[string]bool{}, errSeen: map[string]string{}}
	stop := make(chan struct{})
	beat := make(chan struct{})
	go func() { defer close(beat); d.heartbeat(stop) }()
	defer func() { close(stop); <-beat; d.releaseAll() }()
	for {
		failed, fatal := d.pass(ctx)
		if fatal {
			a.printDeliverJSON(*asJSON, d)
			return 2
		}
		if !*follow || ctx.Err() != nil {
			a.printDeliverJSON(*asJSON, d)
			switch {
			case failed && ctx.Err() == nil:
				return 2
			case !*follow && len(d.parkedNow)+len(d.skippedNow) > 0:
				return 1
			}
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(followEvery):
		}
	}
}

// printDeliverJSON writes the one-shot pass's parked and skipped events.
func (a *app) printDeliverJSON(on bool, d *deliverer) {
	if !on {
		return
	}
	out := struct {
		Parked  []deliverItem `json:"parked"`
		Skipped []deliverItem `json:"skipped"`
	}{Parked: append([]deliverItem{}, d.parkedNow...), Skipped: append([]deliverItem{}, d.skippedNow...)}
	b, err := json.Marshal(out)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(a.stdout, "%s\n", b)
}

// deliverItem is one event a pass parked or skipped.
type deliverItem struct {
	Hook     string `json:"hook"`
	Task     string `json:"task"`
	Event    string `json:"event"`
	Attempts int    `json:"attempts"`
	Reason   string `json:"reason"`
}

// deliverer is one runner: the leases it holds and what it has warned about.
type deliverer struct {
	a      *app
	wf     *workflow.Workflow
	feeder store.Feeder
	common string
	runner workflow.Runner

	// Lock order: the hook state lock, then mu, then a lease's lock. Never
	// take the state lock, or call logf, while holding mu.
	mu      sync.Mutex // guards leases, lost and a.stderr
	leases  map[string]*hookstate.Lease
	lost    map[string]bool            // hooks whose takeover is already logged
	heldBy  map[string]bool            // hooks a live runner holds, already warned about
	held    map[string]map[string]bool // per hook, the logs held back, already warned about
	errSeen map[string]string          // per hook, the stage of the last error logged

	// What the current pass parked or skipped, for the exit code and --json.
	parkedNow, skippedNow []deliverItem
	warnedStart           map[string]bool // hooks whose from: now warning is printed
}

// errLeaseLost ends a hook's pass: its lease was taken over, so nothing more
// is delivered or written for it. It is not a failure.
var errLeaseLost = errors.New("lease lost")

// stageError tags a hook error with where it happened: lease, state or feed.
type stageError struct {
	stage string
	err   error
}

func (e *stageError) Error() string { return e.err.Error() }
func (e *stageError) Unwrap() error { return e.err }

func atStage(stage string, err error) error {
	if err == nil {
		return nil
	}
	return &stageError{stage: stage, err: err}
}

// fatalError stops the runner: a state write failed after the hook program
// ran or the event was parked, so the cursor cannot advance and the same
// event would run again every pass.
type fatalError struct{ err error }

func (e *fatalError) Error() string { return e.err.Error() }
func (e *fatalError) Unwrap() error { return e.err }

// dropLocked removes hook name's lease after a takeover and reports whether
// this is the first the runner has heard of it. d.mu must be held.
func (d *deliverer) dropLocked(name string) bool {
	delete(d.leases, name)
	if d.lost == nil {
		d.lost = map[string]bool{}
	}
	if d.lost[name] {
		return false
	}
	d.lost[name] = true
	return true
}

// holds reports whether the runner still holds hook name's lease.
func (d *deliverer) holds(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.leases[name]
	return ok
}

// update runs hookstate.Update for hook name, checking inside the callback
// that the lease is still this runner's: a takeover writes nothing.
func (d *deliverer) update(name, path string, fn func(*hookstate.State)) error {
	var found error // the takeover this call was first to see
	err := hookstate.Update(path, func(s *hookstate.State) error {
		d.mu.Lock()
		l := d.leases[name]
		if l == nil {
			d.mu.Unlock()
			return errLeaseLost
		}
		if terr := l.Touch(); errors.Is(terr, hookstate.ErrTakenOver) {
			if d.dropLocked(name) {
				found = terr
			}
			d.mu.Unlock()
			return errLeaseLost
		}
		d.mu.Unlock()
		fn(s)
		return nil
	})
	if found != nil {
		d.logf("%s: %v", name, found)
	}
	return err
}

func (d *deliverer) logf(format string, args ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, _ = fmt.Fprintf(d.a.stderr, "rig hooks deliver: "+format+"\n", args...)
}

// heartbeat rewrites every held lease's beat until stop closes.
func (d *deliverer) heartbeat(stop <-chan struct{}) {
	t := time.NewTicker(leaseTouchEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			d.mu.Lock()
			for name, l := range d.leases {
				if err := l.Touch(); err != nil {
					if errors.Is(err, hookstate.ErrTakenOver) {
						// Not ours any more: the next pass must Acquire again.
						if d.dropLocked(name) {
							_, _ = fmt.Fprintf(d.a.stderr, "rig hooks deliver: %s: %v\n", name, err)
						}
						continue
					}
					_, _ = fmt.Fprintf(d.a.stderr, "rig hooks deliver: %s: %v\n", name, err)
				}
			}
			d.mu.Unlock()
		}
	}
}

func (d *deliverer) releaseAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for name, l := range d.leases {
		if err := l.Release(); err != nil {
			_, _ = fmt.Fprintf(d.a.stderr, "rig hooks deliver: %s: release lease: %v\n", name, err)
		}
		delete(d.leases, name)
	}
}

// pass delivers every queued hook once over. A hook's error is logged (once
// while it stays at the same stage) and the other hooks still run; failed
// reports whether any hook failed. fatal means a state write failed after a
// delivery or park: it is logged and the runner must stop.
func (d *deliverer) pass(ctx context.Context) (failed, fatal bool) {
	d.parkedNow, d.skippedNow = nil, nil
	for _, i := range d.wf.QueuedHooks() {
		if ctx.Err() != nil {
			return failed, false
		}
		name := d.wf.HookName(i)
		err := d.hook(ctx, i)
		if err == nil {
			delete(d.errSeen, name)
			continue
		}
		if ctx.Err() != nil {
			return failed, false
		}
		failed = true
		var f *fatalError
		if errors.As(err, &f) {
			d.logf("%s: %v", name, err)
			return true, true
		}
		stage := "other"
		var se *stageError
		if errors.As(err, &se) {
			stage = se.stage
		}
		if d.errSeen[name] != stage {
			d.errSeen[name] = stage
			d.logf("%s: %v", name, err)
		}
	}
	return failed, false
}

func cloneCursor(c *store.Cursor) *store.Cursor {
	n := store.NewCursor()
	if c != nil {
		for k, v := range c.Logs {
			n.Logs[k] = v
		}
	}
	return n
}

// logItems is one log's items in order.
type logItems struct {
	name  string
	items []store.FeedItem
}

func logName(it store.FeedItem) string {
	if it.Task == nil {
		return gitref.NotesRef
	}
	return gitref.TasksPrefix + it.Task.ID
}

func taskKey(it store.FeedItem) string {
	if it.Task == nil {
		return ""
	}
	return it.Task.ID
}

// lease takes hook name's lease unless this runner holds it already. It
// returns false, after one warning, when a live runner holds it.
func (d *deliverer) lease(dir, name string) (bool, error) {
	d.mu.Lock()
	_, have := d.leases[name]
	d.mu.Unlock()
	if have {
		return true, nil
	}
	l, err := hookstate.Acquire(dir, name)
	var held *hookstate.HeldError
	if errors.As(err, &held) {
		if !d.heldBy[name] {
			d.heldBy[name] = true
			d.logf("%s: skipped: %v", name, held)
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	delete(d.heldBy, name)
	d.mu.Lock()
	delete(d.lost, name)
	d.leases[name] = l
	d.mu.Unlock()
	onLease(name, l)
	return true, nil
}

// hook delivers one queued hook's pending events.
func (d *deliverer) hook(ctx context.Context, i int) error {
	name := d.wf.HookName(i)
	h := d.wf.Hooks[i]
	path := hookstate.Path(d.common, d.wf.Name, name)
	if ok, err := d.lease(filepath.Dir(path), name); !ok || err != nil {
		return atStage("lease", err)
	}
	err := d.deliverHook(ctx, i, name, h, path)
	if errors.Is(err, errLeaseLost) {
		return nil // logged once where it was found; not a failure
	}
	return err
}

func (d *deliverer) deliverHook(ctx context.Context, i int, name string, h workflow.Hook, path string) error {
	st, err := hookstate.LoadLocked(path)
	if err != nil {
		return atStage("state", err)
	}
	var cur *store.Cursor
	parked := map[string]map[string]hookstate.Parked{}
	if st != nil {
		cur = st.Cursor
		for k, v := range st.Parked {
			parked[k] = v
		}
	}
	if cur == nil && h.From == "start" {
		cur = store.NewCursor()
	}
	res, err := d.feeder.Feed(ctx, cur)
	if err != nil {
		return atStage("feed", err)
	}
	d.warnHeld(name, res.Held)
	if cur == nil {
		// A new hook starts at the tips now.
		return atStage("state", d.seedCursor(ctx, i, name, path, res.Next))
	}
	work := cloneCursor(cur)
	dirty := false
	var groups []*logItems
	byLog := map[string]*logItems{}
	for _, it := range res.Items {
		n := logName(it)
		g := byLog[n]
		if g == nil {
			g = &logItems{name: n}
			byLog[n] = g
			groups = append(groups, g)
		}
		g.items = append(g.items, it)
	}
	for n, pos := range res.Next.Logs {
		if byLog[n] == nil && work.Logs[n] != pos {
			work.Logs[n] = pos
			dirty = true
		}
	}
	for _, g := range groups {
		old, seen := cur.Logs[g.name]
		base := 0
		if seen {
			base = old.Count
		}
	items:
		for k, it := range g.items {
			key := taskKey(it)
			if len(parked[key]) > 0 {
				break // held back until its parked event is dealt with
			}
			if !d.holds(name) {
				return errLeaseLost // taken over: run nothing more
			}
			out := d.deliver(ctx, i, it)
			switch out.kind {
			case outDropped:
				d.skippedNow = append(d.skippedNow, d.item(name, it, out))
				d.logf("%s: skipped %s of %s: %s", name, it.Event.ID, itemTask(it), out.reason)
			case outAborted:
				return nil
			case outParked:
				if err := d.park(name, path, key, it.Event.ID, out.attempts, out.reason); err != nil {
					if errors.Is(err, errLeaseLost) {
						return err
					}
					return &fatalError{atStage("state", err)}
				}
				if parked[key] == nil {
					parked[key] = map[string]hookstate.Parked{}
				}
				parked[key][it.Event.ID] = hookstate.Parked{Attempts: out.attempts, Reason: out.reason}
				d.parkedNow = append(d.parkedNow, d.item(name, it, out))
				d.logf("%s: parked event %s: %s", name, it.Event.ID, out.reason)
				break items
			}
			// A prefix of the log is done. Its tip stays the old one (or none)
			// so the feed reads the rest again; only a whole log takes the
			// new tip.
			pos := store.LogPos{Tip: old.Tip, Count: base + k + 1}
			if k == len(g.items)-1 {
				pos = res.Next.Logs[g.name]
			}
			work.Logs[g.name] = pos
			dirty = true
			if out.kind == outDelivered {
				if err := d.saveCursor(name, path, cur, work); err != nil {
					if errors.Is(err, errLeaseLost) {
						return err
					}
					return &fatalError{atStage("state", err)}
				}
				dirty = false
				afterCursorSave(name)
			}
		}
	}
	if dirty {
		return atStage("state", d.saveCursor(name, path, cur, work))
	}
	return nil
}

// saveCursor stores c, merged into the stored cursor under the state lock: a
// log this pass moved past base takes c's position, every other log keeps the
// stored one, so an operator's hooks skip on another log survives.
func (d *deliverer) saveCursor(name, path string, base, c *store.Cursor) error {
	c = cloneCursor(c)
	var was map[string]store.LogPos
	if base != nil {
		was = base.Logs
	}
	return d.update(name, path, func(s *hookstate.State) {
		merged := cloneCursor(s.Cursor)
		for n, pos := range c.Logs {
			if old, had := was[n]; !had || old != pos {
				merged.Logs[n] = pos
			}
		}
		s.Cursor = merged
	})
}

// seedCursor gives a hook with no cursor its first one, at the tips next. A
// from: now hook that already has matching events says once that they will
// not be delivered.
func (d *deliverer) seedCursor(ctx context.Context, i int, name, path string, next *store.Cursor) error {
	if d.wf.Hooks[i].From != "start" && !d.warnedStart[name] {
		all, err := d.feeder.Feed(ctx, store.NewCursor())
		if err != nil {
			return atStage("feed", err)
		}
		n := 0
		for _, it := range all.Items {
			if it.Task != nil && it.Task.Workflow.Name != d.wf.Name {
				continue
			}
			if m, err := d.wf.QueuedMatches(i, it.Event); err == nil && m {
				n++
			}
		}
		if n > 0 {
			if d.warnedStart == nil {
				d.warnedStart = map[string]bool{}
			}
			d.warnedStart[name] = true
			d.logf("%s: starting at the current tips; %d earlier matching events will not be delivered (run rig hooks init %s when you add a hook, or set \"from\": \"start\")", name, n, name)
		}
	}
	return d.saveCursor(name, path, nil, next)
}

func itemTask(it store.FeedItem) string {
	if it.Task == nil {
		return "notes"
	}
	return it.Task.Slug
}

func (d *deliverer) item(hook string, it store.FeedItem, out outcome) deliverItem {
	slug := ""
	if it.Task != nil {
		slug = it.Task.Slug
	}
	return deliverItem{Hook: hook, Task: slug, Event: it.Event.ID, Attempts: out.attempts, Reason: out.reason}
}

func (d *deliverer) park(name, path, key, id string, attempts int, reason string) error {
	at := d.a.now().UTC()
	return d.update(name, path, func(s *hookstate.State) {
		if s.Parked[key] == nil {
			s.Parked[key] = map[string]hookstate.Parked{}
		}
		s.Parked[key][id] = hookstate.Parked{Attempts: attempts, Reason: reason, At: at}
	})
}

// warnHeld says once when a log becomes held and once when it is released.
func (d *deliverer) warnHeld(hook string, held []store.HeldLog) {
	prev := d.held[hook]
	now := map[string]bool{}
	for _, h := range held {
		now[h.Name] = true
		if !prev[h.Name] {
			d.logf("%s: %s held: %d unreadable lines in its log", hook, h.Name, h.Skipped)
		}
	}
	for n := range prev {
		if !now[n] {
			d.logf("%s: %s no longer held", hook, n)
		}
	}
	d.held[hook] = now
}

type outKind int

const (
	outDelivered outKind = iota
	outSkipped           // no run needed: another workflow, or no selector matched
	outParked
	outAborted // the runner was interrupted
	outDropped // skipped for a cause that repeats on every try: depth or selector
)

type outcome struct {
	kind     outKind
	attempts int
	reason   string
}

// deliver runs hook i for one event, with retries.
func (d *deliverer) deliver(ctx context.Context, i int, it store.FeedItem) outcome {
	name := d.wf.HookName(i)
	if it.Task != nil && it.Task.Workflow.Name != d.wf.Name {
		return outcome{kind: outSkipped}
	}
	ev := it.Event
	match, err := d.wf.QueuedMatches(i, ev)
	if err != nil {
		return outcome{kind: outDropped, reason: err.Error()}
	}
	if !match {
		return outcome{kind: outSkipped}
	}
	depth := 0
	if ev.Cause != nil {
		depth = ev.Cause.Depth
	}
	if maxDepth, capped := d.wf.QueuedMaxDepth(i); capped && depth > maxDepth {
		return outcome{kind: outDropped, reason: fmt.Sprintf("depth %d exceeds maxDepth %d", depth, maxDepth)}
	}
	var last error
	for n := 1; n <= deliverAttempts; n++ {
		last = d.wf.RunQueued(ctx, d.runner, i, ev, it.Task)
		if last == nil {
			return outcome{kind: outDelivered}
		}
		if ctx.Err() != nil {
			return outcome{kind: outAborted}
		}
		d.logf("%s: event %s attempt %d of %d failed: %v", name, ev.ID, n, deliverAttempts, last)
		if n < deliverAttempts && !deliverSleep(ctx, retryWait(n)) {
			return outcome{kind: outAborted}
		}
	}
	return outcome{kind: outParked, attempts: deliverAttempts, reason: last.Error()}
}
