package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"time"

	"github.com/AindriuB/rig/internal/hookstate"
	"github.com/AindriuB/rig/internal/store"
)

const (
	hooksStatusUsage = "usage: rig hooks status [--json] [--repo <dir>]"
	hooksRetryUsage  = "usage: rig hooks retry <hook> [--repo <dir>]"
	hooksSkipUsage   = "usage: rig hooks skip <hook> <event> [--repo <dir>]"
)

// hookCtx is one queued hook's state file and lease directory.
type hookCtx struct {
	name string
	path string
	dir  string
}

// queuedHook finds the workflow's queued hook called name.
func (a *app) queuedHook(ctx context.Context, w *work, name string) (hookCtx, bool, error) {
	common, err := w.repo.CommonDir(ctx)
	if err != nil {
		return hookCtx{}, false, err
	}
	for _, i := range w.wf.QueuedHooks() {
		if w.wf.HookName(i) == name {
			p := hookstate.Path(common, w.wf.Name, name)
			return hookCtx{name: name, path: p, dir: filepath.Dir(p)}, true, nil
		}
	}
	return hookCtx{}, false, nil
}

// hookIndex is the index of the workflow's hook called name.
func (w *work) hookIndex(name string) int {
	for _, i := range w.wf.QueuedHooks() {
		if w.wf.HookName(i) == name {
			return i
		}
	}
	return -1
}

type parkedOut struct {
	Task     string `json:"task"`
	Event    string `json:"event"`
	Attempts int    `json:"attempts"`
	Reason   string `json:"reason"`
}

type hookOut struct {
	Name      string      `json:"name"`
	Runner    string      `json:"runner"`
	Pid       int         `json:"pid,omitempty"`
	Heartbeat *time.Time  `json:"heartbeat,omitempty"`
	Started   bool        `json:"started"`
	Parked    []parkedOut `json:"parked"`
	Pending   pendingOut  `json:"pending"`
}

// pendingOut counts the events a hook would deliver next: after its cursor,
// matching, and not parked.
type pendingOut struct {
	Count  int        `json:"count"`
	Oldest *time.Time `json:"oldest,omitempty"`
}

// pendingFor counts hook i's pending events. A hook with no cursor counts
// from its effective cursor: every matching event under from: start, and under
// from: now the matching events after each log's earliest parked event.
func (w *work) pendingFor(ctx context.Context, i int, st *hookstate.State) (pendingOut, error) {
	var p pendingOut
	var cur *store.Cursor
	if st != nil {
		cur = st.Cursor
	}
	feeder, ok := w.st.(store.Feeder)
	if !ok {
		return p, errors.New("this store cannot list events across tasks")
	}
	if cur == nil {
		if w.wf.Hooks[i].From != "start" && (st == nil || len(st.Parked) == 0) {
			return p, nil
		}
		var err error
		if cur, err = effectiveCursor(ctx, feeder, w.wf.Hooks[i].From, st); err != nil {
			return p, err
		}
	}
	res, err := feeder.Feed(ctx, cur)
	if err != nil {
		return p, err
	}
	parked := map[string]bool{}
	if st != nil {
		for _, m := range st.Parked {
			for id := range m {
				parked[id] = true
			}
		}
	}
	for _, it := range res.Items {
		if it.Task != nil && it.Task.Workflow.Name != w.wf.Name {
			continue
		}
		if m, err := w.wf.QueuedMatches(i, it.Event); err != nil || !m || parked[it.Event.ID] {
			continue
		}
		p.Count++
		if t := it.Event.Time; p.Oldest == nil || t.Before(*p.Oldest) {
			p.Oldest = &t
		}
	}
	return p, nil
}

func (a *app) hooksStatus(ctx context.Context, args []string) int {
	fs := newFlags()
	repoFlag, asJSON := fs.str("--repo"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) > 0 {
		return a.fail("hooks status", "%s", hooksStatusUsage)
	}
	w, err := a.openWorkPlain(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("hooks status", err)
	}
	out := []hookOut{}
	machine := a.leaseMachine()
	for _, i := range w.wf.QueuedHooks() {
		h, _, err := a.queuedHook(ctx, w, w.wf.HookName(i))
		if err != nil {
			return a.fail("hooks status", "%v", err)
		}
		st, err := hookstate.LoadLocked(h.path)
		if err != nil {
			return a.fail("hooks status", "%v", err)
		}
		o := hookOut{Name: h.name, Runner: "none", Parked: []parkedOut{}}
		holder, live, err := hookstate.Inspect(h.dir, h.name, machine)
		if err != nil {
			return a.fail("hooks status", "%v", err)
		}
		if holder != nil && live {
			o.Runner, o.Pid = "running", holder.PID
			beat := holder.Beat
			o.Heartbeat = &beat
		}
		if o.Pending, err = w.pendingFor(ctx, i, st); err != nil {
			return a.fail("hooks status", "%v", err)
		}
		if st != nil {
			o.Started = st.Cursor != nil || len(st.Parked) > 0
			type row struct {
				p  parkedOut
				at time.Time
			}
			var rows []row
			for key, m := range st.Parked {
				slug := "-"
				if key != "" {
					slug = key
					if t, err := w.st.Task(ctx, key); err == nil {
						slug = t.Slug
					}
				}
				for id, p := range m {
					rows = append(rows, row{parkedOut{slug, id, p.Attempts, p.Reason}, p.At})
				}
			}
			sort.Slice(rows, func(x, y int) bool {
				if !rows[x].at.Equal(rows[y].at) {
					return rows[x].at.Before(rows[y].at)
				}
				if rows[x].p.Task != rows[y].p.Task {
					return rows[x].p.Task < rows[y].p.Task
				}
				return rows[x].p.Event < rows[y].p.Event
			})
			for _, r := range rows {
				o.Parked = append(o.Parked, r.p)
			}
		}
		out = append(out, o)
	}
	if *asJSON {
		b, _ := json.Marshal(struct {
			Hooks []hookOut `json:"hooks"`
		}{out})
		_, _ = fmt.Fprintln(a.stdout, string(b))
		return 0
	}
	for _, o := range out {
		runner := "none"
		if o.Runner == "running" {
			runner = fmt.Sprintf("running (pid %d, last heartbeat %s)", o.Pid, o.Heartbeat.Format(time.RFC3339))
		}
		started := "not started"
		if o.Started {
			started = "started"
		}
		_, _ = fmt.Fprintf(a.stdout, "%s: runner %s, %s, %d parked, %s\n", o.Name, runner, started, len(o.Parked), pendingText(o.Pending))
		for _, p := range o.Parked {
			_, _ = fmt.Fprintf(a.stdout, "  %s  %s  attempts %d  %s\n", p.Task, p.Event, p.Attempts, p.Reason)
		}
	}
	return 0
}

func pendingText(p pendingOut) string {
	if p.Count == 0 || p.Oldest == nil {
		return fmt.Sprintf("%d pending", p.Count)
	}
	return fmt.Sprintf("%d pending (oldest %s)", p.Count, p.Oldest.Format(time.RFC3339))
}

// hooksRetry unparks every parked event of a hook.
func (a *app) hooksRetry(ctx context.Context, args []string) int {
	fs := newFlags()
	repoFlag := fs.str("--repo")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail("hooks retry", "%s", hooksRetryUsage)
	}
	w, err := a.openWorkPlain(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("hooks retry", err)
	}
	h, ok, err := a.queuedHook(ctx, w, pos[0])
	if err != nil {
		return a.fail("hooks retry", "%v", err)
	}
	if !ok {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks retry: no queued hook named %q\n", pos[0])
		return 1
	}
	n := 0
	// Removing the entries resets their attempts: the runner parks afresh.
	// Update is atomic, so a running runner's own change is not lost.
	if st, err := hookstate.LoadLocked(h.path); err != nil {
		return a.fail("hooks retry", "%v", err)
	} else if st == nil {
		_, _ = fmt.Fprintf(a.stdout, "%s: nothing parked\n", h.name)
		return 0
	}
	err = hookstate.Update(h.path, func(s *hookstate.State) error {
		for _, m := range s.Parked {
			n += len(m)
		}
		s.Parked = map[string]map[string]hookstate.Parked{}
		return nil
	})
	if err != nil {
		return a.fail("hooks retry", "%v", err)
	}
	_, _ = fmt.Fprintf(a.stdout, "%s: released %d parked events\n", h.name, n)
	return 0
}

// hooksSkip drops one parked event and moves the hook's cursor past it, as
// the runner does after a success. The runner rewrites the whole cursor, so
// skip takes the hook's lease: a live runner makes it refuse rather than
// lose the move. That can take a watch, so what it writes comes from the state
// read after it.
func (a *app) hooksSkip(ctx context.Context, args []string) int {
	fs := newFlags()
	repoFlag := fs.str("--repo")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 2 {
		return a.fail("hooks skip", "%s", hooksSkipUsage)
	}
	w, err := a.openWorkPlain(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("hooks skip", err)
	}
	h, ok, err := a.queuedHook(ctx, w, pos[0])
	if err != nil {
		return a.fail("hooks skip", "%v", err)
	}
	if !ok {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks skip: no queued hook named %q\n", pos[0])
		return 1
	}
	event := pos[1]
	notParked := func() int {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks skip: event %s is not parked for hook %s\n", event, h.name)
		return 1
	}
	// load reads the state and the key the event is parked under.
	load := func() (st *hookstate.State, key string, found bool, err error) {
		st, err = hookstate.LoadLocked(h.path)
		if err != nil || st == nil {
			return nil, "", false, err
		}
		for k, m := range st.Parked {
			if _, has := m[event]; has && (!found || k < key) {
				key, found = k, true
			}
		}
		return st, key, found, nil
	}
	if _, _, found, err := load(); err != nil {
		return a.fail("hooks skip", "%v", err)
	} else if !found {
		return notParked()
	}
	feeder, ok := w.st.(store.Feeder)
	if !ok {
		return a.fail("hooks skip", "this store cannot list events across tasks")
	}
	lease, err := waitLease(ctx, h.dir, h.name, a.leaseMachine(), func(format string, args ...any) {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks skip: "+format+"\n", args...)
	})
	var held *hookstate.HeldError
	if errors.As(err, &held) {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks skip: %s: %v; stop that runner first, it would undo the skip\n", h.name, held)
		return 1
	}
	if err != nil && ctx.Err() != nil {
		return a.fail("hooks skip", "interrupted; event %s was not skipped", event)
	}
	if err != nil {
		return a.fail("hooks skip", "%v", err)
	}
	defer func() { _ = lease.Release() }()
	st, key, found, err := load()
	if err != nil {
		return a.fail("hooks skip", "%v", err)
	}
	if !found {
		return notParked()
	}
	log := logName(store.FeedItem{Task: taskFor(key)})
	cur := st.Cursor
	if cur == nil {
		cur, err = effectiveCursor(ctx, feeder, w.wf.Hooks[w.hookIndex(h.name)].From, st)
		if err != nil {
			return a.fail("hooks skip", "%v", err)
		}
	}
	pos2, err := skipPos(ctx, feeder, cur, log, event)
	if err != nil {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks skip: %v\n", err)
		return 1
	}
	err = hookstate.Update(h.path, func(s *hookstate.State) error {
		if _, has := s.Parked[key][event]; !has {
			return fmt.Errorf("event %s is no longer parked", event)
		}
		c := cloneCursor(s.Cursor)
		if s.Cursor == nil {
			c = cloneCursor(cur)
		}
		c.Logs[log] = pos2
		s.Cursor = c
		delete(s.Parked[key], event)
		if len(s.Parked[key]) == 0 {
			delete(s.Parked, key)
		}
		return nil
	})
	if err != nil {
		return a.fail("hooks skip", "%v", err)
	}
	_, _ = fmt.Fprintf(a.stdout, "%s: skipped event %s\n", h.name, event)
	return 0
}

// effectiveCursor is the cursor a hook with no saved cursor reads from. Under
// from: start it is empty. Under from: now it is every log's tip, except that
// a log holding a parked event sits just before its earliest parked event, as
// the runner leaves a log it stops in.
func effectiveCursor(ctx context.Context, f store.Feeder, from string, st *hookstate.State) (*store.Cursor, error) {
	if from == "start" {
		return store.NewCursor(), nil
	}
	tips, err := f.Feed(ctx, nil)
	if err != nil {
		return nil, err
	}
	cur := cloneCursor(tips.Next)
	if st == nil || len(st.Parked) == 0 {
		return cur, nil
	}
	all, err := f.Feed(ctx, store.NewCursor())
	if err != nil {
		return nil, err
	}
	index, held := map[string]int{}, map[string]bool{}
	for _, it := range all.Items {
		log := logName(it)
		if _, parked := st.Parked[taskKey(it)][it.Event.ID]; parked && !held[log] {
			held[log] = true
			cur.Logs[log] = store.LogPos{Count: index[log]}
		}
		index[log]++
	}
	return cur, nil
}

// taskFor is a stand-in task carrying only an id, so logName names its log.
func taskFor(id string) *store.Task {
	if id == "" {
		return nil
	}
	return &store.Task{ID: id}
}

// skipPos is the cursor position of log after event, found as the runner
// advances: the old tip with one more event counted, or the new tip when the
// event ends what the feed read.
func skipPos(ctx context.Context, f store.Feeder, cur *store.Cursor, log, event string) (store.LogPos, error) {
	res, err := f.Feed(ctx, cur)
	if err != nil {
		return store.LogPos{}, err
	}
	old, seen := cur.Logs[log]
	base := 0
	if seen {
		base = old.Count
	}
	var items []store.FeedItem
	for _, it := range res.Items {
		if logName(it) == log {
			items = append(items, it)
		}
	}
	for k, it := range items {
		if it.Event.ID != event {
			continue
		}
		if k == len(items)-1 {
			return res.Next.Logs[log], nil
		}
		return store.LogPos{Tip: old.Tip, Count: base + k + 1}, nil
	}
	return store.LogPos{}, fmt.Errorf("event %s is not among the undelivered events of its log", event)
}
