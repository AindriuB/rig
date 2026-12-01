package trackersync

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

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
	// No tracker-sync snapshot: the snapshot stays as the last create or
	// refresh wrote it, so a later refresh compares the task and the tracker
	// against the values the task was last synced with.
	events := []store.Event{rec}
	// The store gives the callback the folded task, not its log, so the
	// guard compares the link with the one the resume was selected on (the
	// selection's PendingAttach ran on that read): a relink writes a new
	// link event, which changes SyncedAt, Rev or Snapshot, and a confirmed
	// attach sets ParentKey.
	_, err = in.Store.Update(ctx, s.task.ID, func(c store.Task, _ []store.Finding) ([]store.Event, error) {
		if c.External == nil || !sameLink(c.External, ext) || strings.EqualFold(c.External.ParentKey, parent) {
			return nil, errors.New("the task's link changed during the push")
		}
		return events, nil
	})
	if err != nil {
		return status, fmt.Errorf("%s is attached to %s, but recording it failed: %w", key, parent, err)
	}
	return status, nil
}

// sameLink reports whether a and b are the same link as the store folded it:
// every field, the snapshot included.
func sameLink(a, b *store.External) bool {
	x, y := *a, *b
	if !x.SyncedAt.Equal(y.SyncedAt) {
		return false
	}
	x.SyncedAt, y.SyncedAt = time.Time{}, time.Time{}
	return reflect.DeepEqual(x, y)
}
