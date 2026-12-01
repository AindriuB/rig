package workflow

import (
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

	for _, tr := range w.AllTransitions {
		if !fromStar(tr) {
			continue
		}
		line := starLine(w, tr, drawn, children, &out)
		out = append(out, line)
	}
	if l := onNewCommitLine(w); l != "" {
		out = append(out, l)
	}
	if _, unreachable := stateOrder(w); len(unreachable) > 0 {
		out = append(out, "unreachable: "+strings.Join(unreachable, ", "))
	}
	return strings.Join(out, "\n") + "\n"
}

// starLine is the line for one "*" transition: its target, then the target's
// subtree. A single child continues on the same line; several go below it,
// already indented, appended to out before the line is returned.
func starLine(w *Workflow, tr Transition, drawn map[string]bool,
	children func(string) []treeEdge, out *[]string) string {
	line := "* → " + tr.To + nodeSuffix(tr)
	if tr.To == Previous || drawn[tr.To] {
		return line + " ↩"
	}
	if _, ok := w.States[tr.To]; !ok {
		return line
	}
	drawn[tr.To] = true
	cur := tr.To
	for {
		kids := children(cur)
		switch {
		case len(kids) == 0:
			return line
		case len(kids) > 1:
			// Several children: head line first, then one line each.
			head := line
			*out = append(*out, head)
			var rest []string
			for i, k := range kids {
				branch := "├─ "
				if i == len(kids)-1 {
					branch = "└─ "
				}
				text := k.to + k.suffix
				if k.to == Previous {
					text = previousNote + k.suffix
				} else if drawn[k.to] {
					text += " ↩"
				} else {
					drawn[k.to] = true
				}
				rest = append(rest, "  "+branch+text)
			}
			*out = append(*out, rest[:len(rest)-1]...)
			return rest[len(rest)-1]
		}
		k := kids[0]
		switch {
		case k.to == Previous:
			return line + " → " + previousNote + k.suffix
		case drawn[k.to]:
			return line + " ↩ " + k.to + k.suffix
		}
		if _, ok := w.States[k.to]; !ok {
			return line + " → " + k.to + k.suffix
		}
		drawn[k.to] = true
		line += " → " + k.to + k.suffix
		cur = k.to
	}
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
