package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/AindriuB/rig/internal/store"
)

// Scratch is the part of a store Try writes to. It must be a throwaway store:
// Try creates tasks in it and moves them.
type Scratch interface {
	CreateTask(ctx context.Context, n store.NewTask) (store.Task, error)
	Update(ctx context.Context, ref string, next func(store.Task, []store.Finding) ([]store.Event, error)) (store.Task, error)
}

// Move statuses.
const (
	MoveOK          = "ok"
	MoveUnreachable = "unreachable"
)

// TryMove is one move Try took, or could not take.
type TryMove struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Takes  string `json:"takes,omitempty"`
	Status string `json:"status"`
	Why    string `json:"why,omitempty"`
	// Assumed lists the gates that need the outside world, taken as passable.
	Assumed []string `json:"assumed,omitempty"`
}

// TryReport is what Try found.
type TryReport struct {
	Moves []TryMove `json:"moves"`
	// Unreached are declared states that neither a move nor a new commit
	// reaches; a state only a new commit reaches counts as reached.
	Unreached []string `json:"unreached"`
	// DeadEnds are non-final states with no move out.
	DeadEnds []string `json:"deadEnds"`
}

// OK reports whether every move is reachable and no state is lost or stuck.
func (r TryReport) OK() bool {
	if len(r.Unreached) > 0 || len(r.DeadEnds) > 0 {
		return false
	}
	for _, m := range r.Moves {
		if m.Status != MoveOK {
			return false
		}
	}
	return true
}

// assumedGate reports whether a gate needs the outside world, so Try takes it
// as passable.
func assumedGate(kind string) bool {
	switch kind {
	case GateShaIsHead, GateShaIs, GateDependsIn, GateCommand, GateEvals, GateClaim:
		return true
	}
	return false
}

type step struct {
	tr Transition
	// head is the branch head at the move; "" leaves the recorded state.
	head string
}

// movedHead is a head no scratch task was moved in at.
const movedHead = "1111111111111111111111111111111111111111"

var errStop = errors.New("move refused")

type walker struct {
	w     *Workflow
	sc    Scratch
	n     int
	args  Args
	field map[string]any
}

// Try walks w breadth-first from its initial state in sc, taking every
// transition. Gates on the outside world (shaIsHead, shaIs, dependsIn,
// command, evals, claim) are assumed passable; fieldSet, counterBelow
// and noOpenFindings are met by the scratch task. A state only a new commit
// reaches is walked from a sha-bound one. Hooks never run. A
// workflow whose only problems are states no move reaches is walked all
// the same, and those states are reported; any other problem is returned
// as an *InvalidError.
func (w *Workflow) Try(ctx context.Context, sc Scratch) (TryReport, error) {
	var bad []Problem
	for _, p := range w.Validate() {
		if !strings.HasPrefix(p.Message, "is not reachable from ") {
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		return TryReport{}, &InvalidError{Name: w.Name, Problems: bad}
	}
	// Check refuses a workflow with an unreachable state, so the walker
	// gets a copy with one extra move from the initial state to each such
	// state. Every reference to those states stays valid, and the walk, which
	// follows only the moves of w, never takes the extra moves.
	sw := w
	if gone := w.unreachable(); len(gone) > 0 {
		c := *w
		c.AllTransitions = slices.Clone(w.AllTransitions)
		for _, n := range gone {
			c.AllTransitions = append(c.AllTransitions, Transition{From: StateList{w.Initial}, To: n, Takes: TakesReason})
		}
		sw = &c
	}
	wk := &walker{w: sw, sc: sc, args: Args{Sha: "0000000000000000000000000000000000000000", PR: 1, Reason: "try"}, field: map[string]any{}}
	for _, tr := range w.AllTransitions {
		for _, g := range tr.Gates {
			if g.Kind == GateFieldSet {
				wk.field[g.Field] = "x"
			}
		}
	}
	rep := TryReport{Moves: []TryMove{}, Unreached: []string{}, DeadEnds: []string{}}
	type item struct {
		state string
		path  []step
		head  string // the head for this state's moves
	}
	seen := map[string]bool{w.Initial: true}
	queue := []item{{state: w.Initial}}
	var bound *item // the first sha-bound state dequeued
	for {
		// Only once no move leads anywhere new does a new commit.
		if len(queue) == 0 {
			if bound == nil || seen[w.OnNewCommit] {
				break
			}
			seen[w.OnNewCommit] = true
			queue = []item{{state: w.OnNewCommit, path: bound.path, head: movedHead}}
		}
		it := queue[0]
		queue = queue[1:]
		if bound == nil && w.States[it.state].ShaBound {
			bound = &it
		}
		for _, tr := range w.Transitions(it.state) {
			m := TryMove{From: it.state, To: tr.To, Takes: tr.Takes}
			chk := tr
			chk.Gates = nil
			for _, g := range tr.Gates {
				if assumedGate(g.Kind) {
					if !slices.Contains(m.Assumed, g.Kind) {
						m.Assumed = append(m.Assumed, g.Kind)
					}
				} else {
					chk.Gates = append(chk.Gates, g)
				}
			}
			task, err := wk.replay(ctx, it.path)
			if err != nil {
				return rep, err
			}
			_, to, why, err := wk.move(ctx, task.ID, step{tr: chk, head: it.head})
			if err != nil {
				return rep, err
			}
			if why != "" {
				m.Status, m.Why = MoveUnreachable, why
			} else {
				m.Status = MoveOK
				if m.To == Previous {
					m.To = to
				}
				if !seen[to] {
					seen[to] = true
					queue = append(queue, item{state: to, path: append(slices.Clone(it.path), step{tr: chk, head: it.head})})
				}
			}
			rep.Moves = append(rep.Moves, m)
		}
	}
	// Moves out of states nothing reaches.
	for _, tr := range w.AllTransitions {
		for _, f := range tr.From {
			if f == AnyState || seen[f] {
				continue
			}
			rep.Moves = append(rep.Moves, TryMove{From: f, To: tr.To, Takes: tr.Takes, Status: MoveUnreachable,
				Why: fmt.Sprintf("no move reaches state %q", f)})
		}
	}
	names := make([]string, 0, len(w.States))
	for n := range w.States {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if !seen[n] {
			rep.Unreached = append(rep.Unreached, n)
		}
		if !w.States[n].Final && len(w.Transitions(n)) == 0 {
			rep.DeadEnds = append(rep.DeadEnds, n)
		}
	}
	return rep, nil
}

// replay creates a scratch task at the initial state and takes path.
func (wk *walker) replay(ctx context.Context, path []step) (store.Task, error) {
	wk.n++
	t, err := wk.sc.CreateTask(ctx, store.NewTask{
		Slug: fmt.Sprintf("try-%d", wk.n), Title: "try", Body: "try", Fields: wk.field,
		Workflow: store.WorkflowRef{Name: wk.w.Name, Version: wk.w.Version}, Initial: wk.w.Initial,
	})
	if err != nil {
		return t, fmt.Errorf("try: create scratch task: %w", err)
	}
	for _, s := range path {
		_, _, why, err := wk.move(ctx, t.ID, s)
		if err != nil {
			return t, err
		}
		if why != "" {
			return t, fmt.Errorf("try: replay refused: %s", why)
		}
	}
	return t, nil
}

// move checks the step's gates and takes it on task ref. why is non-empty when the
// move cannot be taken; err is an error of the scratch store.
func (wk *walker) move(ctx context.Context, ref string, s step) (task store.Task, to, why string, err error) {
	tr := s.tr
	task, err = wk.sc.Update(ctx, ref, func(t store.Task, f []store.Finding) ([]store.Event, error) {
		to = tr.To
		if to == Previous {
			to = t.Previous
		}
		if to == "" {
			why = "the task has no previous state to return to"
			return nil, errStop
		}
		var bad []string
		for _, r := range wk.w.Check(ctx, Env{}, t, f, tr, wk.args) {
			if !r.OK {
				bad = append(bad, r.Gate+": "+r.Message)
			}
		}
		if len(bad) > 0 {
			why = strings.Join(bad, "; ")
			return nil, errStop
		}
		evs, err := wk.w.Events(t, s.head, tr, to, wk.args)
		if err != nil {
			why = err.Error()
			return nil, errStop
		}
		return evs, nil
	})
	if errors.Is(err, errStop) {
		err = nil
	}
	if err != nil {
		err = fmt.Errorf("try: %w", err)
	}
	return task, to, why, err
}
