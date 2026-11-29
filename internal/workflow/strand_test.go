package workflow

import (
	"testing"

	"github.com/AindriuB/rig/internal/store"
)

func TestStrands(t *testing.T) {
	w, _, err := Load("basic")
	if err != nil {
		t.Fatal(err)
	}
	tasks := []store.Task{
		{ID: "1", Short: "t-aaaa", Slug: "fine", State: "active"},
		{ID: "2", Short: "t-bbbb", Slug: "gone", State: "removed"},
	}
	got := w.Strands(tasks)
	if len(got) != 1 || got[0].Slug != "gone" || got[0].Reason == "" {
		t.Fatalf("strands: %+v", got)
	}
	// A state with no move out that is not final strands its tasks.
	w.AllTransitions = w.AllTransitions[:2]
	w.States["stuck"] = State{}
	got = w.Strands([]store.Task{{Slug: "s", State: "stuck"}})
	if len(got) != 1 {
		t.Fatalf("dead end: %+v", got)
	}
}
