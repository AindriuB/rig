// Package taskgraph builds the dependency graph of tasks from their stored
// depends references, finds references that name no task and dependency
// cycles, and renders the graph as text, mermaid or dot.
package taskgraph

import (
	"fmt"
	"sort"
	"strings"
)

// Task is what the graph needs of a task.
type Task struct {
	ID, Short, Slug, State string
	// ExternalKey is the key of the tracker issue the task links, if any.
	ExternalKey string
	// Final is true when State is a final state of the workflow.
	Final bool
	// Refs are the task's depends references: an id, a short id or a slug.
	Refs []string
}

// Name is the slug, or the short id for a task without one.
func (t Task) Name() string {
	if t.Slug == "" {
		return t.Short
	}
	return t.Slug
}

// Missing is a depends reference that resolves to no task.
type Missing struct {
	Task int // index into Graph.Nodes
	Ref  string
}

// Node is a task in the graph. Edges run from a dependency to its dependent.
type Node struct {
	Task
	Deps       []int // nodes this one depends on, sorted
	Dependents []int // nodes that depend on this one, sorted
	OnCycle    bool
}

// Graph is the dependency graph. Nodes, Missing and Cycles are in a stable
// order: by slug, then id.
type Graph struct {
	Nodes   []Node
	Missing []Missing
	// Cycles holds one closed path per cyclic group of tasks, as node indexes
	// with the first repeated at the end.
	Cycles [][]int
}

// Problems reports whether a reference is missing or a cycle exists.
func (g *Graph) Problems() bool { return len(g.Missing) > 0 || len(g.Cycles) > 0 }

// RefsOf reads a depends field value: nil, a list of strings, or a list of
// non-empty strings held in []any.
func RefsOf(v any) ([]string, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case []string:
		return v, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, e := range v {
			s, ok := e.(string)
			if !ok || s == "" {
				return nil, fmt.Errorf("%v is not a task reference", e)
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("%v is not a list of task references", v)
}

func less(a, b Task) bool {
	if a.Slug != b.Slug {
		return a.Slug < b.Slug
	}
	return a.ID < b.ID
}

// Build makes the graph. Its nodes are every task not in a final state plus
// every task one of those depends on; with all, every task.
func Build(tasks []Task, all bool) *Graph {
	sorted := append([]Task(nil), tasks...)
	sort.Slice(sorted, func(i, j int) bool { return less(sorted[i], sorted[j]) })

	// resolve follows store.Resolve: a full id in any case wins, else one
	// match on short id, slug or external key (any case). None or several
	// matches give -1.
	resolve := func(ref string) int {
		if ref == "" {
			return -1
		}
		for i, t := range sorted {
			if strings.EqualFold(t.ID, ref) {
				return i
			}
		}
		found := -1
		for i, t := range sorted {
			if t.Short == ref || (t.Slug != "" && t.Slug == ref) || (t.ExternalKey != "" && strings.EqualFold(t.ExternalKey, ref)) {
				if found >= 0 {
					return -1
				}
				found = i
			}
		}
		return found
	}
	keep := make([]bool, len(sorted))
	for i, t := range sorted {
		if all || !t.Final {
			keep[i] = true
		}
	}
	for _, t := range sorted {
		if !all && t.Final {
			continue
		}
		for _, ref := range t.Refs {
			if j := resolve(ref); j >= 0 {
				keep[j] = true
			}
		}
	}
	at := make(map[int]int)
	g := &Graph{}
	for i, t := range sorted {
		if keep[i] {
			at[i] = len(g.Nodes)
			g.Nodes = append(g.Nodes, Node{Task: t})
		}
	}
	for i, t := range sorted {
		if !keep[i] {
			continue
		}
		n := at[i]
		seen := map[int]bool{}
		for _, ref := range t.Refs {
			j := resolve(ref)
			if j < 0 {
				g.Missing = append(g.Missing, Missing{Task: n, Ref: ref})
				continue
			}
			d, ok := at[j]
			if !ok {
				continue
			}
			if seen[d] {
				continue
			}
			seen[d] = true
			g.Nodes[n].Deps = append(g.Nodes[n].Deps, d)
			g.Nodes[d].Dependents = append(g.Nodes[d].Dependents, n)
		}
	}
	for i := range g.Nodes {
		sort.Ints(g.Nodes[i].Deps)
		sort.Ints(g.Nodes[i].Dependents)
	}
	g.findCycles()
	return g
}

// findCycles finds the strongly connected groups of tasks with more than one
// task or a self-dependency, marks their tasks and records one cycle each,
// starting from the group's lowest task.
func (g *Graph) findCycles() {
	n := len(g.Nodes)
	index := make([]int, n)
	low := make([]int, n)
	on := make([]bool, n)
	for i := range index {
		index[i] = -1
	}
	var stack []int
	var groups [][]int
	next := 0
	var visit func(v int)
	visit = func(v int) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		on[v] = true
		for _, w := range g.Nodes[v].Dependents {
			switch {
			case index[w] < 0:
				visit(w)
				low[v] = min(low[v], low[w])
			case on[w]:
				low[v] = min(low[v], index[w])
			}
		}
		if low[v] != index[v] {
			return
		}
		var group []int
		for {
			w := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			on[w] = false
			group = append(group, w)
			if w == v {
				break
			}
		}
		groups = append(groups, group)
	}
	for v := 0; v < n; v++ {
		if index[v] < 0 {
			visit(v)
		}
	}
	for _, group := range groups {
		self := len(group) == 1 && contains(g.Nodes[group[0]].Dependents, group[0])
		if len(group) < 2 && !self {
			continue
		}
		in := map[int]bool{}
		start := group[0]
		for _, v := range group {
			in[v] = true
			g.Nodes[v].OnCycle = true
			start = min(start, v)
		}
		g.Cycles = append(g.Cycles, cycleFrom(g, start, in))
	}
	sort.Slice(g.Cycles, func(i, j int) bool { return g.Cycles[i][0] < g.Cycles[j][0] })
}

func contains(s []int, v int) bool {
	for _, e := range s {
		if e == v {
			return true
		}
	}
	return false
}

// cycleFrom walks dependent edges inside the group, lowest first, until it is
// back at start. The group is strongly connected, so a path exists.
func cycleFrom(g *Graph, start int, in map[int]bool) []int {
	seen := map[int]bool{}
	path := []int{start}
	var walk func(v int) bool
	walk = func(v int) bool {
		for _, w := range g.Nodes[v].Dependents {
			if !in[w] {
				continue
			}
			if w == start {
				path = append(path, start)
				return true
			}
			if seen[w] {
				continue
			}
			seen[w] = true
			path = append(path, w)
			if walk(w) {
				return true
			}
			path = path[:len(path)-1]
		}
		return false
	}
	seen[start] = true
	walk(start)
	return path
}
