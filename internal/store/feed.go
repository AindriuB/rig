package store

import (
	"context"
	"strings"

	eventlog "github.com/AindriuB/rig-eventlog"
)

// CursorFormat is the cursor file format this rig writes and reads.
const CursorFormat = eventlog.CursorFormat

// Cursor is where a feed reader stopped: per log ref, the tip last read and
// how many events were delivered from it. It is opaque to callers: they load
// it, hand it to Feeder.Feed and save what comes back.
type Cursor = eventlog.Cursor

// LogPos is one log's place in a Cursor.
type LogPos = eventlog.LogPos

// NewCursor returns a cursor that has read nothing: every log is new to it.
func NewCursor() *Cursor { return eventlog.NewCursor() }

// LoadCursor reads the cursor at path. A file that does not exist returns
// nil and no error.
func LoadCursor(path string) (*Cursor, error) { return eventlog.LoadCursor(path) }

// FeedItem is one event the feed delivers. Task is the task folded up to and
// including the event; it is nil for an event of the repository's notes log.
type FeedItem struct {
	Event Event
	Task  *Task
}

// HeldLog is a log the feed did not advance because some of its lines could
// not be read.
type HeldLog struct {
	Name    string // the task's slug, or "notes"
	Skipped int
}

// FeedResult is one scan: the items to deliver, the cursor to save once they
// are delivered, and the logs held back.
type FeedResult struct {
	Items []FeedItem
	Next  *Cursor
	Held  []HeldLog
}

// FeedRun is one log's undelivered items, in write order, with the log's ref
// name for tie-breaking.
type FeedRun struct {
	Ref   string
	Items []FeedItem
}

// MergeFeed merges per-log runs into one slice in global time order. Within a
// run, write order always holds, even when a later event has an earlier time.
// Across runs, the next item is the head with the earliest event time
// (compared as instants); equal times go to the run whose Ref sorts first in
// byte order. The result does not depend on the order of runs.
func MergeFeed(runs []FeedRun) []FeedItem {
	pos := make([]int, len(runs))
	var out []FeedItem
	for {
		best := -1
		for i, r := range runs {
			if pos[i] >= len(r.Items) {
				continue
			}
			if best < 0 {
				best = i
				continue
			}
			a, b := r.Items[pos[i]].Event.Time, runs[best].Items[pos[best]].Event.Time
			if a.Before(b) || (a.Equal(b) && strings.Compare(r.Ref, runs[best].Ref) < 0) {
				best = i
			}
		}
		if best < 0 {
			return out
		}
		out = append(out, runs[best].Items[pos[best]])
		pos[best]++
	}
}

// Feeder is a Store that can list events across all tasks. Feed returns one
// scan's items in global time order: within a log in write order, across logs
// by event time with ties going to the lower ref name (see MergeFeed). Feed
// with a nil cursor returns no items and records each readable log at its tip,
// and a log with unreadable lines at its newest readable ancestor, or not at
// all.
type Feeder interface {
	Feed(ctx context.Context, cur *Cursor) (FeedResult, error)
}
