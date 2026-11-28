package store

import (
	"context"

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

// Feeder is a Store that can list events across all tasks. Feed with a nil
// cursor returns no items and records each readable log at its tip, and a log
// with unreadable lines at its newest readable ancestor, or not at all.
type Feeder interface {
	Feed(ctx context.Context, cur *Cursor) (FeedResult, error)
}
