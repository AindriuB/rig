package workflow

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/store"
)

// Problem is one rule a workflow breaks. Path is the JSON path of the value
// at fault, such as "transitions[3].gates[0].shaIs".
//
// Line and Column (both 1-based, Column counting characters) say where in the
// file the value is, and Suggestion names the closest valid name when one is
// near. Load fills them; Validate alone leaves them zero.
type Problem struct {
	Path       string `json:"path"`
	Message    string `json:"message"`
	Line       int    `json:"line,omitempty"`
	Column     int    `json:"column,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
}

func (p Problem) String() string {
	s := p.Path + ": " + p.Message
	if p.Line > 0 {
		s += fmt.Sprintf(" (line %d, column %d)", p.Line, p.Column)
	}
	if p.Suggestion != "" {
		s += fmt.Sprintf("; did you mean %q?", p.Suggestion)
	}
	return s
}

// hint is what Load needs to suggest a name for a problem: the name given,
// the names it could have been, and the path to locate it at when that is
// not the problem's own.
type hint struct {
	input string
	cands []string
	at    string
}

// InvalidError reports a workflow that parses but breaks the format's rules.
type InvalidError struct {
	Name     string
	Problems []Problem
}

func (e *InvalidError) Error() string {
	parts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		parts[i] = p.String()
	}
	return fmt.Sprintf("workflow %s is invalid: %s", e.Name, strings.Join(parts, "; "))
}

// argPlaceholders are the placeholders a hook or command gate argument may
// be, each as a whole argument.
var argPlaceholders = []string{"{short}", "{id}", "{slug}", "{state}", "{reason}", "{sha}"}

// hookNameRE is what a hook's name looks like.
var hookNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// hookKinds are the event kinds a kind: selector may name.
var hookKinds = []string{
	store.KindCreated, store.KindTransition, store.KindField, store.KindCount,
	store.KindFinding, store.KindFindingStatus, store.KindNote,
	store.KindParent, store.KindExternal, store.KindTrackerSync, store.KindTrackerReport, store.KindTrackerPush,
	store.KindUsage,
}

var fieldTypes = []string{TypeString, TypeText, TypeInt, TypeBool, TypeList, TypeEnum, TypePaths, TypeTasks}

// Validate checks the workflow against the format's rules and returns every
// rule broken, in a stable order. An empty result means the workflow is
// valid.
func (w *Workflow) Validate() []Problem {
	ps, _ := w.validate()
	return ps
}

// validate is Validate with a hint for each problem, in the same order.
func (w *Workflow) validate() ([]Problem, []hint) {
	var ps []Problem
	var hs []hint
	add := func(path, format string, v ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, v...)})
		hs = append(hs, hint{})
	}
	// suggest attaches a hint to the problem just added.
	suggest := func(input string, cands []string, at ...string) {
		h := hint{input: input, cands: cands}
		if len(at) > 0 {
			h.at = at[0]
		}
		hs[len(hs)-1] = h
	}
	declared := func(s string) bool { _, ok := w.States[s]; return ok }
	stateNames := sortedKeys(w.States)

	if w.Name == "" {
		add("name", "is empty")
	}
	if w.Version < 1 {
		add("version", "must be a positive integer")
	}

	// States.
	names := sortedKeys(w.States)
	if len(names) == 0 {
		add("states", "declares no states")
	}
	bound := false
	var dropper string
	for _, n := range names {
		s := w.States[n]
		path := "states." + n
		if n == "" || n == AnyState || strings.HasPrefix(n, "$") {
			add(path, "%q is not a usable state name", n)
		}
		if s.Who != "" && s.Who != WhoAgent && s.Who != WhoHuman {
			add(path+".who", "is %q; want %q or %q", s.Who, WhoAgent, WhoHuman)
		}
		if s.Final && s.ShaBound {
			add(path+".shaBound", "a final state cannot be sha-bound")
		}
		if s.Drop {
			if !s.Final {
				add(path+".drop", "a drop state must be final")
			}
			if dropper != "" {
				add(path+".drop", "state %q is already the drop state; only one state may set it", dropper)
			} else {
				dropper = n
			}
		}
		bound = bound || s.ShaBound
	}
	switch {
	case w.Initial == "":
		add("initial", "is empty")
	case !declared(w.Initial):
		add("initial", "state %q is not declared", w.Initial)
		suggest(w.Initial, stateNames)
	}
	switch {
	case w.OnNewCommit == "" && bound:
		add("onNewCommit", "is empty, but sha-bound states need it")
	case w.OnNewCommit == "":
	case !declared(w.OnNewCommit):
		add("onNewCommit", "state %q is not declared", w.OnNewCommit)
		suggest(w.OnNewCommit, stateNames)
	case w.States[w.OnNewCommit].Final || w.States[w.OnNewCommit].ShaBound:
		add("onNewCommit", "state %q must be neither final nor sha-bound", w.OnNewCommit)
	}
	for _, p := range placeholders(w.Branch) {
		if !slices.Contains(branchPlaceholders, p) {
			add("branch", "unknown placeholder %s; want one of %s", p, strings.Join(branchPlaceholders, " "))
		}
	}

	// Counters and severities, which transitions and gates refer to.
	counters := map[string]bool{}
	for i, c := range w.Counters {
		path := fmt.Sprintf("counters[%d]", i)
		switch {
		case c == "":
			add(path, "is empty")
		case counters[c]:
			add(path, "counter %q is declared twice", c)
		}
		counters[c] = true
	}
	counted := map[string]bool{}
	for _, tr := range w.AllTransitions {
		if tr.Count != "" {
			counted[tr.Count] = true
		}
	}
	for _, c := range sortedKeys(w.BudgetCaps) {
		path := "budgets." + c
		switch {
		case !counters[c] && !counted[c]:
			add(path, "counter %q is neither declared nor counted by a transition", c)
		case w.BudgetCaps[c] < 1:
			add(path, "cap is %d, want at least 1", w.BudgetCaps[c])
		}
	}
	severities := map[string]bool{}
	for i, s := range w.Findings.Severities {
		path := fmt.Sprintf("findings.severities[%d]", i)
		switch {
		case s == "":
			add(path, "is empty")
		case severities[s]:
			add(path, "severity %q is declared twice", s)
		}
		severities[s] = true
	}

	// Fields.
	validateFields(add, suggest, "fields", w.Fields, true)
	validateFields(add, suggest, "findings.fields", w.Findings.Fields, false)

	w.validateTracker(add)
	w.validateEvals(add, suggest)

	// Transitions.
	for i, tr := range w.AllTransitions {
		path := fmt.Sprintf("transitions[%d]", i)
		if len(tr.From) == 0 {
			add(path+".from", "names no state")
		}
		for j, f := range tr.From {
			fp := fmt.Sprintf("%s.from", path)
			if len(tr.From) > 1 {
				fp = fmt.Sprintf("%s[%d]", fp, j)
			}
			switch {
			case f == AnyState:
			case !declared(f):
				add(fp, "state %q is not declared", f)
				suggest(f, stateNames)
			case w.States[f].Final:
				add(fp, "state %q is final and takes no transitions out", f)
			}
		}
		switch {
		case tr.To == Previous:
		case tr.To == "":
			add(path+".to", "is empty")
		case !declared(tr.To):
			add(path+".to", "state %q is not declared", tr.To)
			suggest(tr.To, stateNames)
		}
		switch tr.Takes {
		case "", TakesSha, TakesPR, TakesReason:
		default:
			add(path+".takes", "is %q; want %q, %q or %q", tr.Takes, TakesSha, TakesPR, TakesReason)
		}
		if dropper != "" && tr.To == dropper && tr.Takes != TakesReason {
			add(path+".takes", "a transition into the drop state %q must take %q", dropper, TakesReason)
		}
		if tr.Count != "" && !counters[tr.Count] {
			add(path+".count", "counter %q is not declared", tr.Count)
		}
		for j, g := range tr.Gates {
			gp := fmt.Sprintf("%s.gates[%d]", path, j)
			if g.problem != "" {
				add(gp, "%s", g.problem)
				if strings.HasPrefix(g.problem, "unknown gate") && !slices.Contains(gateKinds, g.Kind) {
					suggest(g.Kind, gateKinds)
				}
				continue
			}
			gp += "." + g.Kind
			switch g.Kind {
			case GateNoOpenFindings:
				for k, s := range g.Severities {
					if !severities[s] {
						add(fmt.Sprintf("%s.severity[%d]", gp, k), "severity %q is not declared in findings.severities", s)
					}
				}
			case GateShaIsHead:
				if tr.Takes != TakesSha {
					add(gp, "needs the transition to take %q", TakesSha)
				}
			case GateShaIs:
				if !declared(g.State) {
					add(gp, "state %q is not declared", g.State)
					suggest(g.State, stateNames)
				}
				if tr.Takes != TakesSha {
					add(gp, "needs the transition to take %q", TakesSha)
				}
			case GateDependsIn:
				for k, s := range g.States {
					if !declared(s) {
						add(fmt.Sprintf("%s[%d]", gp, k), "state %q is not declared", s)
						suggest(s, stateNames)
					}
				}
				if f, ok := w.Fields[DependsField]; !ok || f.Type != TypeTasks {
					add(gp, "needs a %q field of type %q", DependsField, TypeTasks)
				}
			case GateFieldSet:
				if _, ok := w.Fields[g.Field]; !ok && g.Field != "title" && g.Field != "body" {
					add(gp, "field %q is not declared", g.Field)
				}
			case GateCounterBelow:
				if !counters[g.Counter] {
					add(gp+".counter", "counter %q is not declared", g.Counter)
				}
			case GateCommand:
				validateArgv(add, gp, g.Argv)
			case GateEvals:
				for k, n := range g.Stages {
					if _, ok := w.Evals[n]; !ok {
						add(fmt.Sprintf("%s[%d]", gp, k), "stage %q is not declared in evals", n)
						suggest(n, sortedKeys(w.Evals))
					}
				}
			}
		}
	}

	// Routes: no two transitions, nor one transition twice, may take the
	// same from-state to the same target, once from-lists and AnyState are
	// expanded. AnyState expands to every declared state that is not final.
	routes := map[[2]string]int{}
	for i, tr := range w.AllTransitions {
		for _, from := range w.expandFrom(tr) {
			key := [2]string{from, tr.To}
			if j, ok := routes[key]; ok {
				add(fmt.Sprintf("transitions[%d]", i), "route %s → %s is also taken by transitions[%d]", from, tr.To, j)
				continue
			}
			routes[key] = i
		}
	}

	// Hooks.
	hookNames := map[string]int{}
	for i := range w.Hooks {
		h := w.Hooks[i]
		path := fmt.Sprintf("hooks[%d]", i)
		if h.Name != "" && !hookNameRE.MatchString(h.Name) {
			add(path+".name", "is %q; want lower-case letters, digits and '-', starting with a letter or digit, at most 40 long", h.Name)
		}
		if h.Name == "" && h.Mode == ModeQueued {
			add(path+".name", "is required for a queued hook; its cursor is keyed by the name")
		}
		if j, ok := hookNames[w.HookName(i)]; ok {
			add(path+".name", "%q is also the name of hooks[%d]", w.HookName(i), j)
		} else {
			hookNames[w.HookName(i)] = i
		}
		if h.Mode != "" && h.Mode != ModeInline && h.Mode != ModeQueued {
			add(path+".mode", "is %q; want %s or %s", h.Mode, ModeInline, ModeQueued)
		}
		if h.Timeout != "" {
			longest := Limit
			if h.Mode == ModeQueued {
				longest = 30 * time.Minute
			}
			d, err := time.ParseDuration(h.Timeout)
			switch {
			case err != nil || d <= 0:
				add(path+".timeout", "is %q; want a duration above zero such as 10s", h.Timeout)
			case d > longest:
				add(path+".timeout", "is %s; the longest for this mode is %s", h.Timeout, longest)
			}
		}
		for _, e := range h.Env {
			if e == "" || e == "*" {
				add(path+".env", "has the entry %q; want a name or PREFIX*", e)
			}
		}
		if h.From != "" && h.From != "start" && h.From != "now" {
			add(path+".from", "is %q; want start or now", h.From)
		}
		if h.When != "" && h.When != WhenLinked {
			add(path+".when", "is %q; want %s", h.When, WhenLinked)
		}
		if h.MaxDepth != nil && *h.MaxDepth < 1 {
			add(path+".maxDepth", "is %d; want 1 or more", *h.MaxDepth)
		}
		if len(h.On) == 0 {
			add(path+".on", "is empty; want a selector or a list of them")
		}
		wide := false // a selector whose events are not all transitions
		for j, sel := range h.On {
			selAt := path + ".on"
			if len(h.On) > 1 {
				selAt = fmt.Sprintf("%s[%d]", selAt, j)
			}
			event, arg, _ := strings.Cut(sel, ":")
			switch {
			case sel == "transition", sel == "final":
			case (event == "enter" || event == "leave") && arg != "":
				if !declared(arg) {
					add(path+".on", "state %q is not declared", arg)
					suggest(arg, stateNames, selAt)
				}
			case event == "kind" && arg != "":
				if arg == "*" || (arg != store.KindTransition && slices.Contains(hookKinds, arg)) {
					wide = true
				} else if !slices.Contains(hookKinds, arg) {
					add(path+".on", "kind %q is unknown; want * or one of %s", arg, strings.Join(hookKinds, ", "))
					suggest(arg, hookKinds, selAt)
				}
			default:
				add(path+".on", "is %q; want transition, enter:<state>, leave:<state>, kind:<kind> or final", sel)
				suggest("", nil, selAt)
			}
		}
		if len(h.Run) == 0 || h.Run[0] == "" {
			add(path+".run", "is not a non-empty argument vector")
			continue
		}
		validateArgv(add, path+".run", h.Run)
		if wide {
			for _, a := range h.Run {
				if a == "{reason}" || a == "{sha}" {
					add(path+".run", "uses %s, which only a transition has, but a selector fires for other events", a)
				}
			}
		}
	}

	// Reachability, only when the graph is well enough formed to walk.
	if declared(w.Initial) {
		for _, n := range w.unreachable() {
			add("states."+n, "is not reachable from %q", w.Initial)
		}
	}
	return ps, hs
}

// expandFrom returns the states tr leaves: its from-list, with AnyState
// replaced by every declared non-final state other than tr's target, in
// sorted order.
func (w *Workflow) expandFrom(tr Transition) []string {
	var out []string
	for _, f := range tr.From {
		if f != AnyState {
			out = append(out, f)
			continue
		}
		for _, n := range sortedKeys(w.States) {
			if !w.States[n].Final && n != tr.To {
				out = append(out, n)
			}
		}
	}
	return out
}

type addFunc func(path, format string, v ...any)

// suggestFunc attaches a hint to the problem just added.
type suggestFunc func(input string, cands []string, at ...string)

// validateFields checks a fields object. owns is allowed only on task fields.
func validateFields(add addFunc, suggest suggestFunc, base string, fields map[string]Field, task bool) {
	owners := 0
	for _, n := range sortedKeys(fields) {
		f := fields[n]
		path := base + "." + n
		if n == "" {
			add(path, "field name is empty")
		}
		if task && (n == "title" || n == "body") {
			add(path, "%q is a built-in task field", n)
		}
		if !slices.Contains(fieldTypes, f.Type) {
			add(path+".type", "is %q; want one of %s", f.Type, strings.Join(fieldTypes, ", "))
			suggest(f.Type, fieldTypes)
		}
		if f.Type == TypeEnum {
			if len(f.Values) == 0 {
				add(path+".values", "an enum needs values")
			}
			seen := map[string]bool{}
			for i, v := range f.Values {
				if v == "" || seen[v] {
					add(fmt.Sprintf("%s.values[%d]", path, i), "value %q is empty or repeated", v)
				}
				seen[v] = true
			}
		} else if len(f.Values) > 0 {
			add(path+".values", "only an enum takes values")
		}
		if f.Owns {
			owners++
			switch {
			case !task:
				add(path+".owns", "only a task field can be the owns field")
			case f.Type != TypePaths:
				add(path+".owns", "the owns field must be of type %q", TypePaths)
			case owners > 1:
				add(path+".owns", "only one field can be the owns field")
			}
		}
	}
}

// validateArgv checks that every placeholder in argv is known and is a whole
// argument.
func validateArgv(add addFunc, base string, argv []string) {
	for i, a := range argv {
		ph := placeholders(a)
		if len(ph) == 0 {
			continue
		}
		path := fmt.Sprintf("%s[%d]", base, i)
		if len(ph) > 1 || ph[0] != a {
			add(path, "placeholders are substituted only as whole arguments")
			continue
		}
		if !slices.Contains(argPlaceholders, a) {
			add(path, "unknown placeholder %s; want one of %s", a, strings.Join(argPlaceholders, " "))
		}
	}
}

// unreachable returns the declared states neither a path of transitions nor a
// new commit on a sha-bound state reaches from the initial state, sorted.
func (w *Workflow) unreachable() []string {
	seen := map[string]bool{w.Initial: true}
	queue := []string{w.Initial}
	// A Previous target is not declared: it returns to a state already reached.
	reach := func(n string) {
		if _, ok := w.States[n]; ok && !seen[n] {
			seen[n] = true
			queue = append(queue, n)
		}
	}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, tr := range w.Transitions(s) {
			reach(tr.To)
		}
		if w.States[s].ShaBound {
			reach(w.OnNewCommit)
		}
	}
	var out []string
	for _, n := range sortedKeys(w.States) {
		if !seen[n] {
			out = append(out, n)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
