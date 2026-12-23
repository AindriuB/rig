package store

import "testing"

// A snapshot's parent that ValidTrackerParent refuses is never written.
func TestTrackerParentRefused(t *testing.T) {
	var o Options
	free := func(string) bool { return false }
	link := &External{Kind: "github", Key: "2"}
	for name, c := range map[string]struct {
		parent TrackerParent
		ok     bool
	}{
		"issue":    {TrackerParent{Kind: "github", Child: "2", Issue: "1"}, true},
		"foreign":  {TrackerParent{Kind: "github", Child: "2", Foreign: "o/r#1"}, true},
		"no child": {TrackerParent{Kind: "github", Issue: "1"}, false},
		"no kind":  {TrackerParent{Child: "2", Issue: "1"}, false},
		"both":     {TrackerParent{Kind: "github", Child: "2", Issue: "1", Foreign: "o/r#1"}, false},
	} {
		n := NewTask{Slug: "s", Title: "T", Initial: "todo", External: link, Snapshot: map[string]any{}, SnapshotParent: &c.parent}
		if _, err := o.Created(n, free); (err == nil) != c.ok {
			t.Errorf("%s: created: %v", name, err)
		}
		n.SnapshotParent = nil
		created, err := o.Created(n, free)
		if err != nil {
			t.Fatal(err)
		}
		sync, err := NewEvent(KindTrackerSync, TrackerSyncData{Parent: &c.parent})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := o.Stamp([]Event{created}, []Event{sync}); (err == nil) != c.ok {
			t.Errorf("%s: sync: %v", name, err)
		}
	}
}
