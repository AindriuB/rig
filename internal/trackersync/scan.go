package trackersync

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

// attachIncomplete reports whether linked task t has a parent attach that a
// create tried and did not confirm, and returns the parent's issue key and
// the marker of that create's record. It makes no tracker call. All must
// hold: push owns the current link (pushOwned); the local parent is linked
// to the same tracker with a key; the latest keyed record for the link has
// Attach set and no Parent; and ParentKey is not the parent's key. The caller
// checks Caps.Parent. taskOf finds a task by id.
func attachIncomplete(ctx context.Context, in *Input, t store.Task, taskOf func(string) (store.Task, bool)) (string, string, bool, error) {
	if t.External == nil || t.Parent == "" || in.LinkMismatch(t.External, in.Link) != "" {
		return "", "", false, nil
	}
	p, ok := taskOf(t.Parent)
	if !ok || p.External == nil || in.LinkMismatch(p.External, in.Link) != "" || p.External.Key == "" {
		return "", "", false, nil
	}
	if strings.EqualFold(t.External.ParentKey, p.External.Key) {
		return "", "", false, nil
	}
	log, err := in.Store.Events(ctx, t.ID)
	if err != nil {
		return "", "", false, err
	}
	marker, ok := PendingAttach(log, in.Link, t.External.Key)
	return p.External.Key, marker, ok, nil
}

// PendingAttach returns the marker of the create whose attach to a parent is
// pending on the link naming key: push owns the link and its latest keyed
// record has Attach and no Parent.
func PendingAttach(log []store.Event, l Link, key string) (string, bool) {
	own, ok := pushOwned(log, l, key)
	if !ok {
		return "", false
	}
	var d store.TrackerPushData
	if json.Unmarshal(latestKeyed(log, l, key, own.Seq).Data, &d) != nil || d.Attach == "" || d.Parent != "" {
		return "", false
	}
	return d.Marker, true
}

// keyedPush decodes e as a keyed tracker-push record for the tracker naming
// key (in any case).
func keyedPush(e store.Event, l Link, key string) (store.TrackerPushData, bool) {
	var d store.TrackerPushData
	if e.Kind != store.KindTrackerPush || e.V != store.Version || json.Unmarshal(e.Data, &d) != nil || d.Marker == "" || d.Key == "" {
		return d, false
	}
	ok := d.Kind == l.Kind && strings.EqualFold(d.Host, l.Host) && strings.EqualFold(d.Project, l.Project) && strings.EqualFold(d.Key, key)
	return d, ok
}

// pushOwned reports whether push wrote the current link, which names key. It
// did if a keyed record naming that key has the Seq right after the latest
// external event and the same Time: one Update stamps its events with one
// Time and consecutive Seqs, and store.Merge keeps both, so another clone's
// events never change the answer. Position in the log is not used. It returns
// the record's event.
func pushOwned(log []store.Event, l Link, key string) (store.Event, bool) {
	var link *store.Event
	for i := range log {
		if log[i].Kind == store.KindExternal && log[i].V == store.Version {
			link = &log[i]
		}
	}
	if link == nil {
		return store.Event{}, false
	}
	for _, e := range log {
		if _, ok := keyedPush(e, l, key); ok && e.Seq == link.Seq+1 && e.Time.Equal(link.Time) {
			return e, true
		}
	}
	return store.Event{}, false
}

// latestKeyed returns the last keyed record naming key whose Seq is at least
// from (the owning record's, so nothing from before the link counts).
func latestKeyed(log []store.Event, l Link, key string, from int) store.Event {
	var out store.Event
	for _, e := range log {
		if _, ok := keyedPush(e, l, key); ok && e.Seq >= from {
			out = e
		}
	}
	return out
}

// pushSelect returns the tasks to consider, parents first, with each one's
// depth from the pushed root: the task alone, or with tree its subtree.
func pushSelect(root store.Task, all []store.Task, tree bool, treeViews func([]workflow.TaskView) ([]workflow.TaskView, []int)) ([]store.Task, []int) {
	byID := map[string]store.Task{root.ID: root}
	set := []store.Task{root}
	if tree {
		kids := map[string][]store.Task{}
		for i := len(all) - 1; i >= 0; i-- { // oldest first
			kids[all[i].Parent] = append(kids[all[i].Parent], all[i])
		}
		for q := []string{root.ID}; len(q) > 0; q = q[1:] {
			for _, c := range kids[q[0]] {
				if _, seen := byID[c.ID]; seen {
					continue
				}
				byID[c.ID] = c
				set = append(set, c)
				q = append(q, c.ID)
			}
		}
	}
	views := make([]workflow.TaskView, len(set))
	for i, t := range set {
		views[i] = workflow.TaskView{ID: t.ID, Parent: t.Parent}
	}
	views[0].Parent = ""
	ordered, depths := treeViews(views)
	out := make([]store.Task, len(ordered))
	for i, v := range ordered {
		out[i] = byID[v.ID]
	}
	return out, depths
}

// AcceptanceOf is the task's acceptance criteria: the field the workflow's
// tracker map sends as the acceptance attribute.
func AcceptanceOf(wf *workflow.Workflow, t store.Task) []string {
	if wf.Tracker == nil {
		return nil
	}
	for _, name := range sortedKeys(wf.Tracker.Map) {
		if wf.Tracker.Map[name] != workflow.AttrAcceptance {
			continue
		}
		switch v := t.Fields[name].(type) {
		case string:
			var out []string
			for _, l := range strings.Split(v, "\n") {
				if l = strings.TrimSpace(l); l != "" {
					out = append(out, l)
				}
			}
			return out
		case []string:
			return slices.Clone(v)
		case []any:
			var out []string
			for _, x := range v {
				if s, ok := x.(string); ok && s != "" {
					out = append(out, s)
				}
			}
			return out
		}
	}
	return nil
}

// pushIntent returns the latest tracker-push intent (a record without Key) in
// log for the tracker, and the time it was recorded.
func pushIntent(log []store.Event, l Link) (store.TrackerPushData, time.Time, bool) {
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Kind != store.KindTrackerPush || log[i].V != store.Version {
			continue
		}
		var d store.TrackerPushData
		if json.Unmarshal(log[i].Data, &d) != nil || d.Marker == "" || d.Key != "" {
			continue
		}
		if d.Kind == l.Kind && strings.EqualFold(d.Host, l.Host) && strings.EqualFold(d.Project, l.Project) {
			return d, log[i].Time, true
		}
	}
	return store.TrackerPushData{}, time.Time{}, false
}

// sortedKeys returns m's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
