package workflow

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// treeLine is one line of the tree. An expanded state has an action column.
type treeLine struct {
	left     string
	expanded bool
	state    string
}

// treeEdge is one non-star transition out of a state.
type treeEdge struct {
	to     string
	suffix string
}

// RenderTree draws w as an indented tree from its initial state: each state
// is expanded once, later edges to it are leaves marked "↩", then come one
// line per "*" transition, the on-new-commit line and the unreachable states.
// An onNewCommit state not drawn by then is expanded below its line.
func RenderTree(w *Workflow) string {
	drawn := map[string]bool{}
	children := func(name string) []treeEdge {
		var out []treeEdge
		for _, tr := range w.AllTransitions {
			if fromStar(tr) {
				continue
			}
			for _, f := range tr.From {
				if f == name {
					out = append(out, treeEdge{tr.To, nodeSuffix(tr)})
					break
				}
			}
		}
		return out
	}

	var lines []treeLine
	var walk func(name, head, prefix string)
	walk = func(name, head, prefix string) {
		drawn[name] = true
		lines = append(lines, treeLine{left: head, expanded: true, state: name})
		kids := children(name)
		for i, k := range kids {
			branch, next := "├─ ", "│  "
			if i == len(kids)-1 {
				branch, next = "└─ ", "   "
			}
			text := k.to + k.suffix
			switch {
			case k.to == Previous:
				text = previousNote + k.suffix
			case drawn[k.to]:
				text += " ↩"
			default:
				if _, ok := w.States[k.to]; ok {
					walk(k.to, prefix+branch+text, prefix+next)
					continue
				}
			}
			lines = append(lines, treeLine{left: prefix + branch + text})
		}
	}
	if _, ok := w.States[w.Initial]; ok {
		walk(w.Initial, w.Initial+" (start)", "")
	}

	for _, tr := range w.AllTransitions {
		if fromStar(tr) {
			starLine(w, tr, drawn, children, walk, &lines)
		}
	}
	if l := onNewCommitLine(w); l != "" {
		_, declared := w.States[w.OnNewCommit]
		reached, _ := stateOrder(w)
		if declared && !drawn[w.OnNewCommit] && slices.Contains(reached, w.OnNewCommit) {
			walk(w.OnNewCommit, l, "  ")
		} else {
			lines = append(lines, treeLine{left: l})
		}
	}
	col := 0
	for _, l := range lines {
		if l.expanded {
			col = max(col, utf8.RuneCountInString(l.left)+2)
		}
	}
	var out []string
	for _, l := range lines {
		if !l.expanded {
			out = append(out, l.left)
			continue
		}
		s := w.States[l.state]
		action := s.Action
		if action == "" {
			action = "-"
		}
		text := padRight(l.left, col) + action
		if m := stateMarkers(s); len(m) > 0 {
			text += "  " + strings.Join(m, " ")
		}
		out = append(out, text)
	}

	if _, unreachable := stateOrder(w); len(unreachable) > 0 {
		out = append(out, "unreachable: "+strings.Join(unreachable, ", "))
	}
	return strings.Join(out, "\n") + "\n"
}

// starLine appends the lines for one "*" transition: its target, then the
// target's subtree. A single child continues on the same line; several go
// below it, each expanded like any other state.
func starLine(w *Workflow, tr Transition, drawn map[string]bool,
	children func(string) []treeEdge, walk func(name, head, prefix string),
	lines *[]treeLine) {
	line := "* → " + tr.To + nodeSuffix(tr)
	if tr.To == Previous || drawn[tr.To] {
		line += " ↩"
	} else if _, ok := w.States[tr.To]; ok {
		drawn[tr.To] = true
		cur := tr.To
		for {
			kids := children(cur)
			if len(kids) == 0 {
				break
			}
			if len(kids) > 1 {
				*lines = append(*lines, treeLine{left: line})
				for i, k := range kids {
					branch, next := "├─ ", "│  "
					if i == len(kids)-1 {
						branch, next = "└─ ", "   "
					}
					text := k.to + k.suffix
					switch {
					case k.to == Previous:
						text = previousNote + k.suffix
					case drawn[k.to]:
						text += " ↩"
					default:
						if _, ok := w.States[k.to]; ok {
							walk(k.to, "  "+branch+text, "  "+next)
							continue
						}
					}
					*lines = append(*lines, treeLine{left: "  " + branch + text})
				}
				return
			}
			k := kids[0]
			if k.to == Previous {
				line += " → " + previousNote + k.suffix
				break
			}
			if drawn[k.to] {
				line += " ↩ " + k.to + k.suffix
				break
			}
			if _, ok := w.States[k.to]; !ok {
				line += " → " + k.to + k.suffix
				break
			}
			drawn[k.to] = true
			line += " → " + k.to + k.suffix
			cur = k.to
		}
	}
	*lines = append(*lines, treeLine{left: line})
}

// nodeSuffix is the count label and bracketed edge label of a transition,
// each led by a space.
func nodeSuffix(tr Transition) string {
	out := ""
	if c := countLabel(tr); c != "" {
		out += " " + c
	}
	if e := edgeLabel(tr); e != "" {
		out += " [" + e + "]"
	}
	return out
}
