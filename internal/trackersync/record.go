package trackersync

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/workflow"
)

// ownedAfterPush is the mapped fields the tracker owns on a new link: all but
// those push did not send and the task has a value for, which a refresh would
// otherwise overwrite. A nil sent means an earlier run made the issue, so only
// what the issue holds counts as sent.
func ownedAfterPush(in *Input, t store.Task, sent *tracker.NewIssue, issue tracker.Issue) []string {
	wf := in.Workflow
	var held map[string]any
	if sent == nil {
		held = in.OwnedValues(wf, issue, wf.OwnedFields())
	}
	var owned []string
	for _, name := range wf.OwnedFields() {
		attr, _ := wf.AttributeFor(name)
		v := task.CurrentValue(t, name)
		var wasSent bool
		switch {
		case name == "title" && attr == workflow.AttrTitle, name == "body" && attr == workflow.AttrDescription:
			wasSent = true
		case sent == nil:
			wasSent = task.SameValue(v, held[name]) || respelled(wf, name, v, held[name])
		case attr == workflow.AttrAcceptance:
			wasSent = len(sent.Acceptance) > 0
		case attr == workflow.AttrType:
			s, _ := v.(string)
			wasSent = sent.Type != "" && sameType(s, sent.Type)
		}
		if wasSent || isEmpty(v) {
			owned = append(owned, name)
		}
	}
	return owned
}

func isEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []string:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}

// respelled reports whether the mapped type field name holds the tracker's
// type in another letter case.
func respelled(wf *workflow.Workflow, name string, cur, v any) bool {
	attr, _ := wf.AttributeFor(name)
	a, aok := cur.(string)
	b, bok := v.(string)
	return attr == workflow.AttrType && aok && bok && a != b && sameType(a, b)
}

// fieldEvents writes the tracker's values to the owned fields the task has
// empty, when fill, or spells as another letter case of the same type.
func fieldEvents(in *Input, t store.Task, values map[string]any, owned []string, fill bool) ([]store.Event, error) {
	var events []store.Event
	for _, name := range owned {
		v, ok := values[name]
		cur := task.CurrentValue(t, name)
		filled := fill && isEmpty(cur) && !task.SameValue(cur, v)
		if !ok || name == "title" || name == "body" || !(filled || respelled(in.Workflow, name, cur, v)) {
			continue
		}
		ev, err := store.NewEvent(store.KindField, store.FieldData{Name: name, Value: v})
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, nil
}

// snapshotEvents is the tracker-sync snapshot of the owned fields, preceded by
// the field events that leave a refresh of an unchanged issue nothing to write.
func snapshotEvents(in *Input, t store.Task, issue tracker.Issue, owned []string) ([]store.Event, error) {
	values := in.OwnedValues(in.Workflow, issue, owned)
	events, err := fieldEvents(in, t, values, owned, true)
	if err != nil {
		return nil, err
	}
	sync, err := store.NewEvent(store.KindTrackerSync, store.TrackerSyncData{Rev: issue.Rev, Values: values})
	if err != nil {
		return nil, err
	}
	return append(events, sync), nil
}

// pushRecord links the task to the issue and, with snapshot, records the
// tracker-sync snapshot with the issue's revision, in one write. sent is what
// this run created the issue with, or nil when the issue was found by its
// marker. parentKey is recorded only when the parent link is known complete; attach is the parent
// a create tried and failed to attach to.
func pushRecord(ctx context.Context, in *Input, s *pushStep, sent *tracker.NewIssue, issue tracker.Issue, snapshot bool, parentKey, attach string) error {
	typ := issue.Type
	if typ == "" {
		typ = s.typ
	}
	// The keyed record follows the link in the same update: it marks the link
	// as push's own, and with Parent sets ParentKey on fold.
	rec, err := store.NewEvent(store.KindTrackerPush, store.TrackerPushData{
		Marker: s.marker, Kind: in.Link.Kind, Host: in.Link.Host, Project: in.Link.Project,
		Key: issue.Key, Parent: parentKey, Attach: attach,
	})
	if err != nil {
		return err
	}
	_, err = in.Store.Update(ctx, s.task.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		if cur.External != nil {
			return nil, errors.New("the task was linked during the push")
		}
		// Owned comes from the current task: a value set during the create
		// must not be given to the tracker.
		owned := ownedAfterPush(in, cur, sent, issue)
		link, err := store.NewEvent(store.KindExternal, store.ExternalData{
			Kind: in.Link.Kind, Host: in.Link.Host, Project: in.Link.Project, Key: issue.Key,
			URL: issue.URL, Type: typ, Owned: owned, ParentKey: parentKey,
		})
		if err != nil {
			return nil, err
		}
		events := []store.Event{link, rec}
		var more []store.Event
		if snapshot {
			more, err = snapshotEvents(in, cur, issue, owned)
		} else {
			// No revision to snapshot, but the type's spelling is still known.
			more, err = fieldEvents(in, cur, in.OwnedValues(in.Workflow, issue, owned), owned, false)
		}
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
		return events, nil
	})
	return err
}

// pushResume finishes the parent link of a linked task whose attach is not
// recorded, without creating anything. It returns the item status and, for a
// failure, the error.
func pushResume(ctx context.Context, in *Input, s *pushStep, cur store.Task) (string, error) {
	key, parent := cur.External.Key, s.parentKey
	issue, err := in.Tracker.Issue(ctx, key)
	if err != nil {
		return "not-verified", fmt.Errorf("read %s: %w", key, err)
	}
	if issue.Foreign != "" {
		return "wrong-parent", fmt.Errorf("%s is under %s on the tracker, not %s; not moving it", key, issue.Foreign, parent)
	}
	status := "verified"
	switch {
	case issue.Parent != nil && strings.EqualFold(issue.Parent.Key, parent):
	case issue.Parent != nil:
		return "wrong-parent", fmt.Errorf("%s is under %s on the tracker, not %s; not moving it", key, issue.Parent.Key, parent)
	default:
		att, ok := in.Tracker.(tracker.ParentAttacher)
		if !ok {
			return "attach-failed", fmt.Errorf("this tracker cannot attach issues to a parent; attach %s to %s on the tracker, then re-run", key, parent)
		}
		if err := att.AttachParent(ctx, key, parent); err != nil {
			return "attach-failed", fmt.Errorf("attach %s to %s: %w", key, parent, err)
		}
		issue, err = in.Tracker.Issue(ctx, key)
		if err != nil {
			return "not-verified", fmt.Errorf("attached %s to %s, but reading it back failed: %w", key, parent, err)
		}
		if issue.Parent == nil || !strings.EqualFold(issue.Parent.Key, parent) {
			return "not-verified", fmt.Errorf("attached %s to %s, but the tracker does not show that parent", key, parent)
		}
		status = "attached"
	}
	// No external event: a link event would reset the history `rig tracker
	// report` checks for duplicates. The keyed record sets ParentKey on fold.
	ext := cur.External
	rec, err := store.NewEvent(store.KindTrackerPush, store.TrackerPushData{
		Marker: s.marker, Kind: ext.Kind, Host: ext.Host, Project: ext.Project, Key: ext.Key, Parent: parent,
	})
	if err != nil {
		return status, err
	}
	// The callback runs on the log the append commits against, so the guard
	// is the selection's own predicate (PendingAttach) on the current log. A
	// snapshot is added only to a link that has none and only when the
	// resume's read has a revision; otherwise the snapshot stays as the last
	// create or refresh wrote it, so a later refresh compares against the
	// values the task was last synced with.
	_, _, err = in.Store.UpdateLog(ctx, s.task.ID, func(c store.Task, _ []store.Finding, log []store.Event) ([]store.Event, error) {
		if c.External == nil || !strings.EqualFold(c.External.Key, key) || strings.EqualFold(c.External.ParentKey, parent) {
			return nil, errors.New("the task's link changed during the push")
		}
		if _, ok := PendingAttach(log, in.Link, c.External.Key); !ok {
			return nil, errors.New("the task's link changed during the push")
		}
		events := []store.Event{rec}
		if c.External.SyncedAt.IsZero() && issue.Rev != "" {
			more, err := snapshotEvents(in, c, issue, c.External.Owned)
			if err != nil {
				return nil, err
			}
			events = append(events, more...)
		}
		return events, nil
	})
	if err != nil {
		return status, fmt.Errorf("%s is attached to %s, but recording it failed: %w", key, parent, err)
	}
	return status, nil
}
