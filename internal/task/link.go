package task

import (
	"fmt"
	"slices"
	"strings"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

// SplitRef splits `<key>` or `<kind>:<key>` into the kind and the key.
// prefixed says whether a kind was written, so ":12" is a (bad) kind and not
// the absence of one.
func SplitRef(ref string) (kind, key string, prefixed bool) {
	kind, key, prefixed = strings.Cut(ref, ":")
	if !prefixed {
		return "", ref, false
	}
	return kind, key, true
}

// TreeViews orders views parents first, each task's children right after it,
// and returns each one's depth.
func TreeViews(views []workflow.TaskView) ([]workflow.TaskView, []int) {
	present := make(map[string]bool, len(views))
	kids := map[string][]int{}
	for _, v := range views {
		present[v.ID] = true
	}
	var roots []int
	for i, v := range views {
		if v.Parent == "" || !present[v.Parent] {
			roots = append(roots, i)
		} else {
			kids[v.Parent] = append(kids[v.Parent], i)
		}
	}
	out := make([]workflow.TaskView, 0, len(views))
	depths := make([]int, 0, len(views))
	seen := make([]bool, len(views))
	var walk func(i, depth int)
	walk = func(i, depth int) {
		if seen[i] {
			return
		}
		seen[i] = true
		out, depths = append(out, views[i]), append(depths, depth)
		for _, c := range kids[views[i].ID] {
			walk(c, depth+1)
		}
	}
	for _, i := range roots {
		walk(i, 0)
	}
	// Only a corrupt log has a parent cycle with no root: show it anyway.
	for i := range views {
		walk(i, 0)
	}
	return out, depths
}

// OwnedRefusal is the refusal for a change to a field the tracker owns on a
// linked task, or nil when t is not linked or no owned field is in changed.
func OwnedRefusal(refuse Refuse, t store.Task, changed map[string]any) error {
	if t.External == nil {
		return nil
	}
	owned := t.External.Owned
	var hit []string
	for _, n := range sortedNames(changed) {
		if slices.Contains(owned, n) {
			hit = append(hit, n)
		}
	}
	if len(hit) == 0 {
		return nil
	}
	return refuse(fmt.Sprintf("%s: owned by the %s issue %s; change it there, or run `rig task unlink %s` to make it the task's own",
		strings.Join(hit, ", "), t.External.Kind, t.External.Key, t.Short))
}
