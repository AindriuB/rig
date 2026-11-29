package workflow

import (
	"testing"

	"github.com/AindriuB/rig/internal/store"
)

func TestQueuedHooksSelectAndDepth(t *testing.T) {
	three := 3
	w := &Workflow{Hooks: []Hook{
		{Name: "inline", On: StateList{"kind:*"}, Run: []string{"x"}},
		{Name: "q", Mode: ModeQueued, On: StateList{"kind:note"}, Run: []string{"x"}, MaxDepth: &three},
		{Name: "q2", Mode: ModeQueued, On: StateList{"kind:note"}, Run: []string{"x"}},
	}}
	if got := w.QueuedHooks(); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("QueuedHooks = %v", got)
	}
	if m, _ := w.QueuedMatches(1, store.Event{Kind: "note"}); !m {
		t.Error("kind:note did not match a note")
	}
	if m, _ := w.QueuedMatches(1, store.Event{Kind: "count"}); m {
		t.Error("kind:note matched a count")
	}
	if m, ok := w.QueuedMaxDepth(1); !ok || m != 3 {
		t.Errorf("maxDepth = %d, %v; want 3, true", m, ok)
	}
	if _, ok := w.QueuedMaxDepth(2); ok {
		t.Error("a hook with no maxDepth has a cap")
	}
}

// A queued when:linked hook is delivered without running for an unlinked task.
func TestRunQueuedWhenLinked(t *testing.T) {
	r, exe, out := helperRunner(t)
	w := hookWF(Hook{Name: "q", Mode: ModeQueued, On: StateList{"kind:*"}, Run: []string{exe, "q"}, When: WhenLinked})
	ev, _ := store.NewEvent(store.KindCount, store.CountData{Counter: "n", By: 1})
	if err := w.RunQueued(ctx, r, 0, ev, &store.Task{ID: "01Y", Short: "t-2"}); err != nil {
		t.Fatal(err)
	}
	if err := w.RunQueued(ctx, r, 0, ev, nil); err != nil {
		t.Fatal(err)
	}
	if n := recordCount(t, out); n != 0 {
		t.Fatalf("ran %d times", n)
	}
	linked := &store.Task{ID: "01X", Short: "t-1", External: &store.External{Kind: "github", Key: "12"}}
	if err := w.RunQueued(ctx, r, 0, ev, linked); err != nil {
		t.Fatal(err)
	}
	if n := len(records(t, out)); n != 1 {
		t.Fatalf("linked ran %d times", n)
	}
}
