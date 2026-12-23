package workflow

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// Notes the tree and graph views share.
const (
	anyNote      = "◀── any non-final state"
	previousNote = "↩ previous state"
)

// gateLabel is a gate's short label in the tree and graph views.
func gateLabel(g Gate) string {
	switch g.Kind {
	case "":
		return "gate"
	case GateFieldSet:
		return g.Field + " set"
	case GateDependsIn:
		return "deps " + strings.Join(g.States, "|")
	case GateCounterBelow:
		return fmt.Sprintf("%s < %d", g.Counter, g.Max)
	case GateNoOpenFindings:
		return "no open findings"
	case GateShaIsHead:
		return "sha is head"
	case GateShaIs:
		return "sha = " + g.State
	case GateCommand:
		return "command"
	case GateEvals:
		return "evals " + strings.Join(g.Stages, "|")
	case GateClaim:
		return "claim held"
	}
	return g.Kind
}

// edgeLabel joins a transition's gate labels and its takes, or is "".
func edgeLabel(tr Transition) string {
	var parts []string
	for _, g := range tr.Gates {
		parts = append(parts, gateLabel(g))
	}
	if tr.Takes != "" {
		parts = append(parts, "takes "+tr.Takes)
	}
	return strings.Join(parts, ", ")
}

// countLabel says which counter a transition adds one to, or is "".
func countLabel(tr Transition) string {
	if tr.Count == "" {
		return ""
	}
	return "(" + tr.Count + " += 1)"
}

// stateMarkers lists the markers that apply to a state, in display order.
func stateMarkers(s State) []string {
	var out []string
	if s.Who == WhoHuman {
		out = append(out, "(human)")
	}
	if s.Final {
		out = append(out, "(final)")
	}
	if s.Drop {
		out = append(out, "(drop)")
	}
	return out
}

func fromStar(tr Transition) bool {
	for _, f := range tr.From {
		if f == AnyState {
			return true
		}
	}
	return false
}

// starTargets lists the targets of transitions from "*", in file order,
// without repeats.
func starTargets(w *Workflow) []string {
	var out []string
	seen := map[string]bool{}
	for _, tr := range w.AllTransitions {
		if fromStar(tr) && !seen[tr.To] {
			seen[tr.To] = true
			out = append(out, tr.To)
		}
	}
	return out
}

// stateOrder is the states in display order: those reached depth-first from
// the initial state, then from each "*" target, then from onNewCommit when a
// sha-bound state is reached, and the rest sorted by name.
func stateOrder(w *Workflow) (reached, unreachable []string) {
	seen := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		if name == Previous || seen[name] {
			return
		}
		if _, ok := w.States[name]; !ok {
			return
		}
		seen[name] = true
		reached = append(reached, name)
		for _, tr := range w.AllTransitions {
			if fromStar(tr) {
				continue
			}
			for _, f := range tr.From {
				if f == name {
					visit(tr.To)
					break
				}
			}
		}
	}
	visit(w.Initial)
	for _, t := range starTargets(w) {
		visit(t)
	}
	if slices.ContainsFunc(reached, func(n string) bool { return w.States[n].ShaBound }) {
		visit(w.OnNewCommit)
	}
	for name := range w.States {
		if !seen[name] {
			unreachable = append(unreachable, name)
		}
	}
	sort.Strings(unreachable)
	return reached, unreachable
}

// onNewCommitLine is the on-new-commit line, or "" when the workflow sets none.
func onNewCommitLine(w *Workflow) string {
	if w.OnNewCommit == "" {
		return ""
	}
	return "on new commit → " + w.OnNewCommit
}

// padRight pads s with spaces to col runes, or adds two spaces when it is
// already that wide.
func padRight(s string, col int) string {
	n := utf8.RuneCountInString(s)
	if n >= col {
		return s + "  "
	}
	return s + strings.Repeat(" ", col-n)
}
