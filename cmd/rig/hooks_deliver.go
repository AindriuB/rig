package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/AindriuB/rig/internal/claim"
	"github.com/AindriuB/rig/internal/config"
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

// brokenPipe asks for SIGPIPE, so a write to a broken stderr returns an error
// instead of killing the runner. Ignoring it would pass on to hook programs.
var brokenPipe = make(chan os.Signal, 1)

// Seams the tests replace.
var (
	// deliverRunner makes the runner queued hooks run through; dir is the
	// repository root.
	deliverRunner = func(dir string) workflow.Runner { return workflow.ProcRunner{Dir: dir} }
	// deliverSleep waits d, or returns false when ctx ends first.
	deliverSleep = sleepFor
	// lookSleep is the pause between two passes of --follow, and between two
	// looks at a lease being watched; lookNow is the clock of those looks.
	lookSleep = sleepFor
	lookNow   = time.Now
	// leaseTouchEvery is how often a held lease's heartbeat is rewritten.
	leaseTouchEvery = 30 * time.Second
	// afterCursorSave runs after a delivered event's cursor save succeeded and
	// before the next event is delivered.
	afterCursorSave = func(_ string) {}
	// onLease sees every lease the runner takes.
	onLease = func(_ string, _ *hookstate.Lease) {}
)

func sleepFor(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return ctx.Err() == nil
	}
}

// retryWait is the wait after the n-th failed attempt (n from 1): 1 s,
// doubling, never more than 5 min.
func retryWait(n int) time.Duration {
	d := deliverWaitFirst
	for i := 1; i < n && d < deliverWaitCap; i++ {
		d *= 2
	}
	return min(d, deliverWaitCap)
}

// leaseMachine is this machine's id for hook leases, or "" when it cannot be
// read: leases are then judged by their process alone.
func (a *app) leaseMachine() string {
	home, err := a.homeDir()
	if err != nil {
		return ""
	}
	id, err := claim.MachineID(filepath.Join(home, config.Dir))
	if err != nil {
		return ""
	}
	return id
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
	// Nothing in this run waits for output: stderr only queues until the end.
	signal.Notify(brokenPipe, syscall.SIGPIPE)
	stderr, signalled := a.stderr, ctx
	ctx, cancel := context.WithCancel(ctx) // also cancelled when stderr's reader is gone
	defer cancel()
	limit := 0
	if *follow {
		limit = followQueueLimit
	}
	queue := newOutputQueue(stderr, limit, cancel)
	a.stderr = queue
	var doc []byte // --json, printed after all the messages
	defer func() {
		if doc != nil {
			queue.print(a.stdout, doc)
		}
		a.stderr = stderr
		if !queue.finish(signalled, *follow) {
			a.stderr = io.Discard // for the update pass
		}
	}()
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
		machine: a.leaseMachine(), following: *follow,
		leases: map[string]*hookstate.Lease{}, lost: map[string]bool{}, heldBy: map[string]bool{},
		held: map[string]map[string]bool{}, errSeen: map[string]string{}}
	stop := make(chan struct{})
	beat := make(chan struct{})
	go func() { defer close(beat); d.heartbeat(stop) }()
	defer func() { close(stop); <-beat; d.releaseAll() }()
	if *follow {
		return d.follow(ctx)
	}
	failed, fatal := d.pass(ctx)
	if *asJSON {
		doc = deliverJSON(d)
	}
	switch {
	case fatal:
		return 2
	case failed && ctx.Err() == nil:
		return 2
	case len(d.parkedNow)+len(d.skippedNow) > 0:
		return 1
	}
	return 0
}

// follow runs one worker per queued hook for the run's life: each worker
// delivers its hook, waits followEvery and goes again, so a hook that is
// retrying holds no other hook back. A fatal error stops the runner (exit 2);
// a cancelled ctx stops every worker and the run exits 0.
func (d *deliverer) follow(ctx context.Context) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var fatalHit atomic.Bool
	queued := d.wf.QueuedHooks()
	if len(queued) == 0 {
		d.logf("no queued hooks in workflow %s; waiting until interrupted", d.wf.Name)
		<-ctx.Done()
		return 0
	}
	for _, i := range queued {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if _, fatal := d.hookPass(ctx, i); fatal {
					fatalHit.Store(true)
					cancel()
					return
				}
				if !lookSleep(ctx, followEvery) {
					return
				}
			}
		}()
	}
	wg.Wait()
	if fatalHit.Load() {
		return 2
	}
	return 0
}

// deliverJSON is the one-shot pass's parked and skipped events, one line.
func deliverJSON(d *deliverer) []byte {
	out := struct {
		Parked  []deliverItem `json:"parked"`
		Skipped []deliverItem `json:"skipped"`
	}{Parked: append([]deliverItem{}, d.parkedNow...), Skipped: append([]deliverItem{}, d.skippedNow...)}
	b, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	return append(b, '\n')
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
	// machine is this machine's id, or "".
	machine string
	// following is set under --follow: each pass looks at a held lease once.
	following bool

	// Lock order: the hook state lock, then mu, then a lease's lock. Never
	// take the state lock, or call logf, while holding mu.
	mu      sync.Mutex // guards the maps and lists below it, and a.stderr
	leases  map[string]*hookstate.Lease
	lost    map[string]bool            // hooks whose takeover is already logged
	heldBy  map[string]bool            // hooks another runner holds or may, already warned about
	held    map[string]map[string]bool // per hook, the logs held back, already warned about
	errSeen map[string]string          // per hook, the stage of the last error logged

	// What the current pass parked or skipped, for the exit code and --json.
	parkedNow, skippedNow []deliverItem
	warnedStart           map[string]bool // hooks whose from: now warning is printed
	warnedForeign         map[string]bool // hooks whose other-workflow count is printed
	// watches is, under --follow, each hook's watch of another machine's lease.
	// A Watch is used by its hook's worker alone.
	watches map[string]*hookstate.Watch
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

// confirm reports whether the runner still holds hook name's lease, checking
// the lease file as Touch does rather than the in-memory map alone. A takeover
// drops the lease and is logged once.
func (d *deliverer) confirm(name string) bool {
	d.mu.Lock()
	l := d.leases[name]
	if l == nil {
		// Dropped (a takeover the heartbeat or update saw): stop. A runner
		// that never acquired one is not held to it.
		lost := d.lost[name]
		d.mu.Unlock()
		return !lost
	}
	terr := l.Touch()
	if !errors.Is(terr, hookstate.ErrTakenOver) {
		d.mu.Unlock()
		return true
	}
	first := d.dropLocked(name)
	d.mu.Unlock()
	if first {
		d.logf("%s: %v", name, terr)
	}
	return false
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

// pass delivers every queued hook once over, each in its own goroutine so a
// hook that is retrying holds no other back, and returns when all are done.
// A hook's error is logged (once while it stays at the same stage); failed
// reports whether any hook failed. fatal means a state write failed after a
// delivery or park: it is logged, the other workers are stopped, and the
// runner must stop.
func (d *deliverer) pass(ctx context.Context) (failed, fatal bool) {
	d.mu.Lock()
	d.parkedNow, d.skippedNow = nil, nil
	d.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var failedHit, fatalHit atomic.Bool
	for _, i := range d.wf.QueuedHooks() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, fa := d.hookPass(ctx, i)
			if f {
				failedHit.Store(true)
			}
			if fa {
				fatalHit.Store(true)
				cancel()
			}
		}()
	}
	wg.Wait()
	return failedHit.Load(), fatalHit.Load()
}

// hookPass delivers hook i once over and logs its error, once while it stays
// at the same stage. It is one worker's whole turn.
func (d *deliverer) hookPass(ctx context.Context, i int) (failed, fatal bool) {
	if ctx.Err() != nil {
		return false, false
	}
	name := d.wf.HookName(i)
	err := d.hook(ctx, i)
	if err == nil {
		d.mu.Lock()
		delete(d.errSeen, name)
		d.mu.Unlock()
		return false, false
	}
	if ctx.Err() != nil {
		return false, false
	}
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
	d.mu.Lock()
	again := d.errSeen[name] == stage
	d.errSeen[name] = stage
	d.mu.Unlock()
	if !again {
		d.logf("%s: %v", name, err)
	}
	return true, false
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

// waitLease takes hook name's lease for a command that runs once. It waits
// only to watch another machine's old lease, after telling say so: until the
// watch ends, the lease changes (a *hookstate.HeldError) or ctx ends.
func waitLease(ctx context.Context, dir, name, machine string, say func(format string, args ...any)) (*hookstate.Lease, error) {
	w := &hookstate.Watch{Now: lookNow}
	var first *hookstate.Holder
	for {
		l, err := w.Acquire(dir, name, machine)
		var held *hookstate.HeldError
		if !errors.As(err, &held) || !held.Watched {
			return l, err
		}
		if first == nil {
			first = &held.Holder
			say("%s: watching the lease of another machine for %d seconds (last heartbeat %s); it is taken over if it does not change",
				name, int(hookstate.WatchFor.Seconds()), first.Beat.Format(time.RFC3339))
		} else if !held.Holder.SameBeat(*first) {
			return nil, held
		}
		if !lookSleep(ctx, followEvery) {
			return nil, ctx.Err()
		}
	}
}

// look looks once at hook name's lease, for --follow.
func (d *deliverer) look(dir, name string) (*hookstate.Lease, error) {
	d.mu.Lock()
	w := d.watches[name]
	if w == nil {
		w = &hookstate.Watch{Now: lookNow}
		if d.watches == nil {
			d.watches = map[string]*hookstate.Watch{}
		}
		d.watches[name] = w
	}
	d.mu.Unlock()
	return w.Acquire(dir, name, d.machine)
}

// lease takes hook name's lease unless this runner holds it already. It
// returns false, after one warning, when another runner holds it, or may.
func (d *deliverer) lease(ctx context.Context, dir, name string) (bool, error) {
	d.mu.Lock()
	_, have := d.leases[name]
	d.mu.Unlock()
	if have {
		return true, nil
	}
	var l *hookstate.Lease
	var err error
	if d.following {
		l, err = d.look(dir, name)
	} else {
		l, err = waitLease(ctx, dir, name, d.machine, d.logf)
	}
	var held *hookstate.HeldError
	if errors.As(err, &held) {
		d.mu.Lock()
		seen := d.heldBy[name]
		d.heldBy[name] = true
		d.mu.Unlock()
		if !seen {
			d.logf("%s: skipped: %v", name, held)
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	d.mu.Lock()
	delete(d.heldBy, name)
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
	if ok, err := d.lease(ctx, filepath.Dir(path), name); !ok || err != nil {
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
		// A new hook starts at its effective cursor: the tips, except a log
		// holding a parked event sits before it.
		eff, err := effectiveCursor(ctx, d.feeder, h.From, st)
		if err != nil {
			return atStage("feed", err)
		}
		return atStage("state", d.seedCursor(ctx, i, name, path, eff))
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
	passed := map[string]int{} // matching events of other workflows, by name
	defer d.warnForeign(name, passed)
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
			case outForeign:
				passed[it.Task.Workflow.Name]++
			case outDropped:
				d.mu.Lock()
				d.skippedNow = append(d.skippedNow, d.item(name, it, out))
				d.mu.Unlock()
				d.logf("%s: skipped %s of %s: %s", name, it.Event.ID, itemTask(it), out.reason)
			case outAborted:
				return nil
			case outLost:
				return errLeaseLost // taken over during the try: write nothing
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
				d.mu.Lock()
				d.parkedNow = append(d.parkedNow, d.item(name, it, out))
				d.mu.Unlock()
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
	d.mu.Lock()
	warned := d.warnedStart[name]
	d.mu.Unlock()
	if d.wf.Hooks[i].From != "start" && !warned {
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
			d.mu.Lock()
			if d.warnedStart == nil {
				d.warnedStart = map[string]bool{}
			}
			d.warnedStart[name] = true
			d.mu.Unlock()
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

// warnForeign says, once per hook and run, how many matching events a pass
// passed over because their tasks belong to another workflow.
func (d *deliverer) warnForeign(hook string, passed map[string]int) {
	if len(passed) == 0 {
		return
	}
	d.mu.Lock()
	said := d.warnedForeign[hook]
	if d.warnedForeign == nil {
		d.warnedForeign = map[string]bool{}
	}
	d.warnedForeign[hook] = true
	d.mu.Unlock()
	if said {
		return
	}
	n := 0
	for _, c := range passed {
		n += c
	}
	d.logf("%s: passed over %d matching events of tasks created under another workflow: %s", hook, n, strings.Join(slices.Sorted(maps.Keys(passed)), ", "))
}

// warnHeld says once when a log becomes held and once when it is released.
func (d *deliverer) warnHeld(hook string, held []store.HeldLog) {
	now := map[string]bool{}
	for _, h := range held {
		now[h.Name] = true
	}
	d.mu.Lock()
	prev := d.held[hook]
	d.held[hook] = now
	d.mu.Unlock()
	for _, h := range held {
		if !prev[h.Name] {
			d.logf("%s: %s held: %d unreadable lines in its log", hook, h.Name, h.Skipped)
		}
	}
	for n := range prev {
		if !now[n] {
			d.logf("%s: %s no longer held", hook, n)
		}
	}
}

type outKind int

const (
	outDelivered outKind = iota
	outSkipped           // no run needed: no selector matched
	outForeign           // no run: matched, but the task is another workflow's
	outParked
	outAborted // the runner was interrupted
	outDropped // skipped for a cause that repeats on every try: depth or selector
	outLost    // the lease was taken over: no program ran for this try
)

type outcome struct {
	kind     outKind
	attempts int
	reason   string
}

// deliver runs hook i for one event, with retries.
func (d *deliverer) deliver(ctx context.Context, i int, it store.FeedItem) outcome {
	name := d.wf.HookName(i)
	ev := it.Event
	if it.Task != nil && it.Task.Workflow.Name != d.wf.Name {
		if m, err := d.wf.QueuedMatches(i, ev); err == nil && m {
			return outcome{kind: outForeign}
		}
		return outcome{kind: outSkipped}
	}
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
		if !d.confirm(name) {
			return outcome{kind: outLost}
		}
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
