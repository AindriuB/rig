package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCursorRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c")
	if c, err := LoadCursor(p); c != nil || err != nil {
		t.Fatalf("missing file: %v, %v", c, err)
	}
	c := NewCursor()
	c.Logs["refs/rig/notes"] = LogPos{Tip: "abc", Count: 2}
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := LoadCursor(p)
	if err != nil || got.Logs["refs/rig/notes"] != (LogPos{Tip: "abc", Count: 2}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(p)); len(ents) != 1 {
		t.Fatalf("temp file left behind: %v", ents)
	}
	_ = os.WriteFile(p, []byte(`{"format":9,"logs":{}}`), 0o644)
	if _, err := LoadCursor(p); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func feedItem(id string, at time.Time) FeedItem {
	return FeedItem{Event: Event{ID: id, Time: at}}
}

func mergedIDs(runs []FeedRun) []string {
	var ids []string
	for _, it := range MergeFeed(runs) {
		ids = append(ids, it.Event.ID)
	}
	return ids
}

func TestMergeFeedOrder(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	// "a" has a backwards time: write order holds within it.
	a := FeedRun{Ref: "refs/rig/tasks/a", Items: []FeedItem{feedItem("a1", at(5)), feedItem("a2", at(1))}}
	b := FeedRun{Ref: "refs/rig/tasks/b", Items: []FeedItem{feedItem("b1", at(2)), feedItem("b2", at(6))}}
	want := "b1 a1 a2 b2"
	for _, runs := range [][]FeedRun{{a, b}, {b, a}} {
		if got := strings.Join(mergedIDs(runs), " "); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	// Equal instants in different zones tie: notes before tasks, tasks by id.
	zone := time.FixedZone("x", 3600)
	n := FeedRun{Ref: "refs/rig/notes", Items: []FeedItem{feedItem("n", at(3).In(zone))}}
	c := FeedRun{Ref: "refs/rig/tasks/c", Items: []FeedItem{feedItem("c", at(3))}}
	d := FeedRun{Ref: "refs/rig/tasks/b", Items: []FeedItem{feedItem("b", at(3))}}
	if got := strings.Join(mergedIDs([]FeedRun{c, d, n}), " "); got != "n b c" {
		t.Fatalf("ties: got %q", got)
	}
}
