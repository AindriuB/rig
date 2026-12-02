package workflow

import (
	"strings"
	"unicode/utf8"
)

// graphEdge is one (source, target) pair of non-"*" transitions between
// states of the workflow; tr is the first transition that makes it.
type graphEdge struct {
	from, to string
	tr       Transition
}

// graphLane is one vertical lane, spanning rows top to bottom. A left lane
// is one back edge: its target is the top row, its source the bottom. A right
// lane serves one target (the bottom row), joined by every source.
type graphLane struct {
	top, bottom int
	joints      map[int]bool // rows where the lane joins the centre column
	target      int
}

// RenderGraph draws w with git-style lanes: the longest path from the initial
// state down the centre, back edges on the left, forward skips on the right,
// then the footers.
func RenderGraph(w *Workflow) string {
	var edges []graphEdge
	edgeAt := map[[2]string]int{}
	for _, tr := range w.AllTransitions {
		if fromStar(tr) || tr.To == Previous {
			continue
		}
		if _, ok := w.States[tr.To]; !ok {
			continue
		}
		for _, f := range tr.From {
			if _, ok := w.States[f]; !ok || f == tr.To {
				continue
			}
			k := [2]string{f, tr.To}
			if _, ok := edgeAt[k]; !ok {
				edgeAt[k] = len(edges)
				edges = append(edges, graphEdge{f, tr.To, tr})
			}
		}
	}
	hasEdge := func(a, b string) bool { _, ok := edgeAt[[2]string{a, b}]; return ok }

	reached, unreachable := stateOrder(w)
	var lines, footer []string
	if len(reached) > 0 {
		lines, footer = drawGraph(w, edges, edgeAt, hasEdge, reached)
	}
	if l := onNewCommitLine(w); l != "" {
		footer = append(footer, l)
	}
	if len(unreachable) > 0 {
		footer = append(footer, "unreachable: "+strings.Join(unreachable, ", "))
	}
	if len(footer) > 0 && len(lines) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, footer...)
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// mainPath is the longest simple path from the initial state. Ties go to a
// path that ends in a state with no way out, then to the one whose edges come
// first in file order.
func mainPath(w *Workflow, edges []graphEdge) []int {
	out := map[string][]int{}
	for i, e := range edges {
		out[e.from] = append(out[e.from], i)
	}
	var best, cur []int
	onPath := map[string]bool{w.Initial: true}
	better := func() bool {
		if len(cur) != len(best) {
			return len(cur) > len(best)
		}
		if len(cur) == 0 {
			return false
		}
		sinkC := len(out[edges[cur[len(cur)-1]].to]) == 0
		sinkB := len(out[edges[best[len(best)-1]].to]) == 0
		if sinkC != sinkB {
			return sinkC
		}
		for i := range cur {
			if cur[i] != best[i] {
				return cur[i] < best[i]
			}
		}
		return false
	}
	var walk func(name string)
	walk = func(name string) {
		if better() {
			best = append([]int(nil), cur...)
		}
		for _, i := range out[name] {
			to := edges[i].to
			if onPath[to] {
				continue
			}
			onPath[to] = true
			cur = append(cur, i)
			walk(to)
			cur = cur[:len(cur)-1]
			onPath[to] = false
		}
	}
	walk(w.Initial)
	return best
}

func drawGraph(w *Workflow, edges []graphEdge, edgeAt map[[2]string]int,
	hasEdge func(a, b string) bool, reached []string) (lines, footer []string) {
	path := mainPath(w, edges)
	onMain := map[int]bool{}
	var rows []string
	rows = append(rows, w.Initial)
	for _, i := range path {
		onMain[i] = true
		rows = append(rows, edges[i].to)
	}
	inRows := map[string]bool{}
	for _, r := range rows {
		inRows[r] = true
	}
	var rest []string
	for _, s := range reached {
		if !inRows[s] {
			rest = append(rest, s)
		}
	}
	for i, s := range rest {
		if hasEdge(w.Initial, s) && hasEdge(s, w.Initial) {
			rows = append([]string{s}, rows...)
			rest = append(rest[:i:i], rest[i+1:]...)
			break
		}
	}
	rows = append(rows, rest...)
	rowOf := map[string]int{}
	for i, r := range rows {
		rowOf[r] = i
	}

	// Classify the edges.
	mutual := map[int]bool{} // edges drawn as ⇅
	var backs []graphLane
	rightBy := map[int]*graphLane{}
	var rightOrder []int
	for i, e := range edges {
		if _, ok := rowOf[e.from]; !ok {
			continue
		}
		s, t := rowOf[e.from], rowOf[e.to]
		switch {
		case t == s+1 && hasEdge(e.to, e.from), t == s-1 && hasEdge(e.to, e.from):
			mutual[i] = true
		case t > s+1:
			l := rightBy[t]
			if l == nil {
				l = &graphLane{top: s, bottom: t, joints: map[int]bool{t: true}, target: t}
				rightBy[t] = l
				rightOrder = append(rightOrder, t)
			}
			l.top = min(l.top, s)
			l.joints[s] = true
		case t < s:
			backs = append(backs, graphLane{top: t, bottom: s,
				joints: map[int]bool{t: true, s: true}, target: t})
		}
	}
	var rights []graphLane
	for _, t := range rightOrder {
		rights = append(rights, *rightBy[t])
	}
	sortLanes(backs)
	sortLanes(rights)
	nl, nr := len(backs), len(rights)
	node := 2 * nl

	// Row texts and right-hand texts.
	n := len(rows)
	texts := make([]string, n)
	rights2 := make([]string, n)
	width := 0
	for i, name := range rows {
		s := w.States[name]
		t := name
		if name == w.Initial {
			t += "  (start)"
		}
		for _, st := range starTargets(w) {
			if st == name {
				t += " " + anyNote
				break
			}
		}
		for _, tr := range w.AllTransitions {
			if tr.To == Previous && !fromStar(tr) && listHas(tr.From, name) {
				t += " " + previousNote
				break
			}
		}
		texts[i] = t
		width = max(width, node+2+utf8.RuneCountInString(t))
		action := s.Action
		if action == "" {
			action = "-"
		}
		parts := stateMarkers(s)
		seen := map[string]bool{}
		for _, tr := range w.AllTransitions {
			if c := countLabel(tr); c != "" && tr.To == name && !seen[c] {
				seen[c] = true
				parts = append(parts, c)
			}
		}
		if len(parts) > 0 {
			action += "  " + strings.Join(parts, " ")
		}
		rights2[i] = action
	}
	connLabels := make([]string, n)
	connChar := make([]rune, n)
	for i := 0; i+1 < n; i++ {
		a, b := rows[i], rows[i+1]
		switch {
		case hasEdge(a, b) && hasEdge(b, a):
			connChar[i] = '⇅'
			if l := edgeLabel(edges[edgeAt[[2]string{a, b}]].tr); l != "" {
				connLabels[i] = "↓ " + l
			}
		case hasEdge(a, b):
			connChar[i] = '│'
			if onMain[edgeAt[[2]string{a, b}]] {
				connLabels[i] = edgeLabel(edges[edgeAt[[2]string{a, b}]].tr)
			}
		}
		if connLabels[i] != "" {
			width = max(width, node+5+utf8.RuneCountInString(connLabels[i]))
		}
	}
	r0 := width + 3 // room for "◀─" or "─" after the widest row text
	total := r0
	if nr > 0 {
		total = r0 + 2*nr
	}
	laneX := func(side, k int) int {
		if side == 0 {
			return 2 * (nl - 1 - k)
		}
		return r0 + 2*k
	}

	emit := func(cells []rune, right string) {
		lines = append(lines, strings.TrimRight(string(cells)+right, " "))
	}
	for i := range rows {
		cells := blankCells(total)
		cells[node] = '●'
		put(cells, node+2, texts[i])
		leftLanes(cells, backs, nl, i, node)
		rightLanes(cells, rights, laneX, i, node+2+utf8.RuneCountInString(texts[i]))
		emit(cells, rights2[i])
		if i+1 == n {
			break
		}
		cells = blankCells(total)
		for k, l := range backs {
			if l.top <= i && i+1 <= l.bottom {
				cells[laneX(0, k)] = '│'
			}
		}
		for k, l := range rights {
			if l.top <= i && i+1 <= l.bottom {
				cells[laneX(1, k)] = '│'
			}
		}
		if connChar[i] != 0 {
			cells[node] = connChar[i]
			put(cells, node+5, connLabels[i])
		}
		emit(cells, "")
	}

	// Footers.
	type group struct {
		sources []string
		to      string
		label   string
	}
	var groups []group
	for i, e := range edges {
		if _, ok := rowOf[e.from]; !ok || onMain[i] || (mutual[i] && rowOf[e.to] > rowOf[e.from]) {
			continue
		}
		l := edgeLabel(e.tr)
		if l == "" {
			continue
		}
		found := false
		for g := range groups {
			if groups[g].to == e.to && groups[g].label == l {
				groups[g].sources = append(groups[g].sources, e.from)
				found = true
				break
			}
		}
		if !found {
			groups = append(groups, group{[]string{e.from}, e.to, l})
		}
	}
	if len(groups) > 0 {
		footer = append(footer, "edges:")
		col := 0
		var heads []string
		for _, g := range groups {
			h := "  " + strings.Join(g.sources, "|") + " → " + g.to
			heads = append(heads, h)
			col = max(col, utf8.RuneCountInString(h)+2)
		}
		for i, g := range groups {
			footer = append(footer, padRight(heads[i], col)+g.label)
		}
	}
	return lines, footer
}

func listHas(l StateList, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// sortLanes orders lanes shortest first, then by target row; a stable
// insertion sort keeps file order for the rest.
func sortLanes(ls []graphLane) {
	for i := 1; i < len(ls); i++ {
		for j := i; j > 0; j-- {
			a, b := ls[j-1], ls[j]
			la, lb := a.bottom-a.top, b.bottom-b.top
			if la < lb || (la == lb && a.target <= b.target) {
				break
			}
			ls[j-1], ls[j] = b, a
		}
	}
}

func blankCells(n int) []rune {
	c := make([]rune, n)
	for i := range c {
		c[i] = ' '
	}
	return c
}

func put(cells []rune, at int, s string) {
	for _, r := range s {
		if at < len(cells) {
			cells[at] = r
		}
		at++
	}
}

// dirs sets the four directions a lane cell joins; boxRune turns them into a
// box-drawing character.
type dirs struct{ u, d, l, r bool }

func boxRune(d dirs) rune {
	switch d {
	case dirs{u: true, d: true}, dirs{u: true}, dirs{d: true}:
		return '│'
	case dirs{l: true, r: true}, dirs{l: true}, dirs{r: true}:
		return '─'
	case dirs{d: true, r: true}:
		return '┌'
	case dirs{d: true, l: true}:
		return '┐'
	case dirs{u: true, r: true}:
		return '└'
	case dirs{u: true, l: true}:
		return '┘'
	case dirs{u: true, d: true, r: true}:
		return '├'
	case dirs{u: true, d: true, l: true}:
		return '┤'
	case dirs{d: true, l: true, r: true}:
		return '┬'
	case dirs{u: true, l: true, r: true}:
		return '┴'
	case dirs{u: true, d: true, l: true, r: true}:
		return '┼'
	}
	return ' '
}

// leftLanes draws row i's cells of the left lanes: the horizontal from the
// outermost lane that joins this row to the node, with an arrow at a target.
func leftLanes(cells []rune, lanes []graphLane, nl, i, node int) {
	x := func(k int) int { return 2 * (nl - 1 - k) }
	outer, target := -1, false
	for k, l := range lanes {
		if l.top <= i && i <= l.bottom && l.joints[i] && (outer < 0 || x(k) < x(outer)) {
			outer = k
		}
		if l.target == i {
			target = true
		}
	}
	for k, l := range lanes {
		if i < l.top || i > l.bottom {
			continue
		}
		d := dirs{u: i > l.top, d: i < l.bottom}
		if outer >= 0 && x(k) >= x(outer) {
			d.r = true
			d.l = x(k) > x(outer)
		}
		cells[x(k)] = boxRune(d)
	}
	if outer < 0 {
		return
	}
	for p := x(outer) + 1; p < node; p++ {
		if cells[p] == ' ' {
			cells[p] = '─'
		}
	}
	if target {
		cells[node-1] = '▶'
	}
}

// rightLanes draws row i's cells of the right lanes: the horizontal from the
// end of the row text to the farthest lane that joins this row.
func rightLanes(cells []rune, lanes []graphLane, laneX func(side, k int) int,
	i, textEnd int) {
	far, target := -1, false
	for k, l := range lanes {
		if l.top <= i && i <= l.bottom && l.joints[i] {
			far = k
		}
		if l.target == i {
			target = true
		}
	}
	for k, l := range lanes {
		if i < l.top || i > l.bottom {
			continue
		}
		d := dirs{u: i > l.top, d: i < l.bottom}
		if far >= 0 && k <= far {
			d.l = true
			// A mid-lane joint ends in ┤ (no arm, else ┼); a lane's end row keeps
			// the arm so it draws ┬/┴ and the line continues.
			d.r = k < far && (!l.joints[i] || i == l.top || i == l.bottom)
		}
		cells[laneX(1, k)] = boxRune(d)
	}
	if far < 0 {
		return
	}
	for p := textEnd + 1; p < laneX(1, far); p++ {
		if cells[p] == ' ' {
			cells[p] = '─'
		}
	}
	if target {
		cells[textEnd+1] = '◀'
	}
}
