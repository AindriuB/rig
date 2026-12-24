package workflow

import (
	"fmt"
	"sort"
	"strings"
)

// Explanation is a workflow said in plain words: its states, its moves with
// one sentence each, and its hooks.
type Explanation struct {
	Name    string         `json:"name"`
	Version int            `json:"version"`
	Initial string         `json:"initial"`
	States  []ExplainState `json:"states"`
	Moves   []ExplainMove  `json:"moves"`
	Hooks   []ExplainHook  `json:"hooks,omitempty"`
	// Budgets says each counter's cap.
	Budgets []ExplainBudget `json:"budgets,omitempty"`
}

// ExplainBudget is one budget.
type ExplainBudget struct {
	Counter  string `json:"counter"`
	Cap      int    `json:"cap"`
	Sentence string `json:"sentence"`
}

// ExplainState is one state.
type ExplainState struct {
	Name     string `json:"name"`
	Initial  bool   `json:"initial,omitempty"`
	Final    bool   `json:"final,omitempty"`
	Drop     bool   `json:"drop,omitempty"`
	Who      string `json:"who"`
	Action   string `json:"action,omitempty"`
	ShaBound bool   `json:"shaBound,omitempty"`
}

// ExplainMove is one transition.
type ExplainMove struct {
	From     []string      `json:"from"`
	To       string        `json:"to"`
	Takes    string        `json:"takes,omitempty"`
	Count    string        `json:"count,omitempty"`
	Gates    []ExplainGate `json:"gates,omitempty"`
	Sentence string        `json:"sentence"`
}

// ExplainGate is one gate of a move.
type ExplainGate struct {
	Kind     string `json:"kind"`
	Sentence string `json:"sentence"`
}

// ExplainHook is one hook.
type ExplainHook struct {
	Name string   `json:"name"`
	On   []string `json:"on"`
	Mode string   `json:"mode"`
	From string   `json:"from,omitempty"`
	When string   `json:"when,omitempty"`
}

// Explain describes w in plain words.
func (w *Workflow) Explain() Explanation {
	ex := Explanation{Name: w.Name, Version: w.Version, Initial: w.Initial}
	names := make([]string, 0, len(w.States))
	for n := range w.States {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s := w.States[n]
		who := s.Who
		if who == "" {
			who = WhoAgent
		}
		ex.States = append(ex.States, ExplainState{Name: n, Initial: n == w.Initial,
			Final: s.Final, Drop: s.Drop, Who: who, Action: s.Action, ShaBound: s.ShaBound})
	}
	for _, tr := range w.AllTransitions {
		m := ExplainMove{From: append([]string(nil), tr.From...), To: tr.To, Takes: tr.Takes, Count: tr.Count}
		var clauses []string
		for _, g := range tr.Gates {
			s := gateSentence(g)
			if g.Kind == GateEvals {
				s += w.evalRequirements(g.Stages)
			}
			m.Gates = append(m.Gates, ExplainGate{Kind: g.Kind, Sentence: s})
			clauses = append(clauses, s)
		}
		switch tr.Takes {
		case TakesSha:
			clauses = append(clauses, "takes a sha")
		case TakesPR:
			clauses = append(clauses, "takes a pull request number")
		case TakesReason:
			clauses = append(clauses, "takes a reason")
		}
		if tr.Count != "" {
			clauses = append(clauses, "adds one to counter "+tr.Count)
			if c, ok := w.Budget(tr.Count); ok {
				clauses = append(clauses, fmt.Sprintf("is refused once %s reaches its budget of %d", tr.Count, c))
			}
		}
		if len(clauses) == 0 {
			clauses = []string{"no conditions"}
		}
		to := tr.To
		if to == Previous {
			to = "the previous state"
		}
		from := make([]string, len(tr.From))
		for i, f := range tr.From {
			from[i] = f
			if f == AnyState {
				from[i] = "any state"
			}
		}
		m.Sentence = fmt.Sprintf("%s -> %s: %s", strings.Join(from, ", "), to, strings.Join(clauses, "; "))
		ex.Moves = append(ex.Moves, m)
	}
	for i, h := range w.Hooks {
		mode := h.Mode
		if mode == "" {
			mode = ModeInline
		}
		ex.Hooks = append(ex.Hooks, ExplainHook{Name: w.HookName(i), On: append([]string(nil), h.On...),
			Mode: mode, From: h.From, When: h.When})
	}
	for _, c := range sortedKeys(w.BudgetCaps) {
		ex.Budgets = append(ex.Budgets, ExplainBudget{Counter: c, Cap: w.BudgetCaps[c],
			Sentence: fmt.Sprintf("counter %s may be spent %d times; a move that counts it is refused after that", c, w.BudgetCaps[c])})
	}
	return ex
}

// evalRequirements says what the stages ask beyond a passing record, or "".
func (w *Workflow) evalRequirements(stages []string) string {
	var parts []string
	for _, name := range stages {
		var needs []string
		if f := w.Evals[name].SpecField; f != nil {
			needs = append(needs, "spec equal to field "+*f)
		}
		if f := w.Evals[name].CriteriaField; f != nil {
			needs = append(needs, "criteria exactly the IDs in field "+*f)
		}
		if len(needs) > 0 {
			parts = append(parts, name+": "+strings.Join(needs, ", "))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}

// gateSentence says what a gate needs, in plain words.
func gateSentence(g Gate) string {
	switch g.Kind {
	case GateNoOpenFindings:
		return "needs no open findings of severity " + strings.Join(g.Severities, ", ")
	case GateShaIsHead:
		return "needs the given sha to be the branch head"
	case GateShaIs:
		return "needs the given sha to be the one recorded entering " + g.State
	case GateDependsIn:
		return "needs every task in " + DependsField + " to be in " + strings.Join(g.States, " or ")
	case GateFieldSet:
		return "needs field " + g.Field + " to be set"
	case GateCounterBelow:
		return fmt.Sprintf("needs counter %s to be below %d", g.Counter, g.Max)
	case GateCommand:
		return "needs the command " + strings.Join(g.Argv, " ") + " to succeed"
	case GateEvals:
		return "needs a passing record at the branch head for " + strings.Join(g.Stages, ", ")
	case GateClaim:
		return "needs the task's current claim, when it has one"
	}
	return "needs gate " + g.Kind
}
