package trackersync

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/tracker"
)

// pushRecord links the task to the issue and, with snapshot, records the
// tracker-sync snapshot with the issue's revision, in one write. parentKey is
// recorded only when the parent link is known complete; attach is the parent
// a create tried and failed to attach to.
func pushRecord(ctx context.Context, in *Input, s *pushStep, issue tracker.Issue, snapshot bool, parentKey, attach string) error {
	owned := in.Workflow.OwnedFields()
	typ := issue.Type
	if typ == "" {
		typ = s.typ
	}
	link, err := store.NewEvent(store.KindExternal, store.ExternalData{
		Kind: in.Link.Kind, Host: in.Link.Host, Project: in.Link.Project, Key: issue.Key,
		URL: issue.URL, Type: typ, Owned: owned, ParentKey: parentKey,
	})
	if err != nil {
		return err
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
	events := []store.Event{link, rec}
	if snapshot {
		sync, err := store.NewEvent(store.KindTrackerSync, store.TrackerSyncData{Rev: issue.Rev, Values: in.OwnedValues(in.Workflow, issue, owned)})
		if err != nil {
			return err
		}
		events = append(events, sync)
	}
	_, err = in.Store.Update(ctx, s.task.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		if cur.External != nil {
			return nil, errors.New("the task was linked during the push")
		}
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
			sync, err := store.NewEvent(store.KindTrackerSync, store.TrackerSyncData{Rev: issue.Rev, Values: in.OwnedValues(in.Workflow, issue, in.Workflow.OwnedFields())})
			if err != nil {
				return nil, err
			}
			events = append(events, sync)
		}
		return events, nil
	})
	if err != nil {
		return status, fmt.Errorf("%s is attached to %s, but recording it failed: %w", key, parent, err)
	}
	return status, nil
}
