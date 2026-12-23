package memstore

import (
	"context"
	"testing"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store {
		return New(store.Options{Actor: "tester"})
	})
}

func TestCause(t *testing.T) {
	storetest.Cause(t, func(_ *testing.T, o store.Options) store.Store { return New(o) })
}

func TestOnce(t *testing.T) {
	storetest.Once(t, func(_ *testing.T, o store.Options) (store.Store, func(store.Options) store.Store) {
		s := New(o)
		return s, func(o store.Options) store.Store {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.opts = o.WithDefaults()
			return s
		}
	})
}

func TestAddNoteKeepsSha(t *testing.T) {
	ctx := context.Background()
	s := New(store.Options{Actor: "tester"})
	task, err := s.CreateTask(ctx, store.NewTask{Slug: "a", Title: "A", Workflow: store.WorkflowRef{Name: "basic", Version: 1}, Initial: "todo"})
	if err != nil {
		t.Fatal(err)
	}
	const sha = "0123456789abcdef0123456789abcdef01234567"
	n, err := s.AddNote(ctx, store.Note{Task: task.ID, Kind: "k", Text: "x", Sha: sha})
	if err != nil || n.Sha != sha {
		t.Fatalf("AddNote = %+v, %v", n, err)
	}
	got, err := s.Notes(ctx, store.NoteFilter{Task: task.ID})
	if err != nil || len(got) != 1 || got[0].Sha != sha {
		t.Fatalf("Notes = %+v, %v", got, err)
	}
}

func TestAuditB4Names(t *testing.T) {
	storetest.Names(t, func(*testing.T) store.Store { return New(store.Options{Actor: "tester"}) })
}

func TestAuditF6OnceAfterCreate(t *testing.T) {
	storetest.OnceAfterCreate(t, func(_ *testing.T, o store.Options) (store.Store, func(store.Options) store.Store) {
		s := New(o)
		return s, func(o store.Options) store.Store {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.opts = o.WithDefaults()
			return s
		}
	})
}

// Two tasks an older rig gave one slug resolve by short id and full id, take
// writes, and are ambiguous by slug.
func TestOldTasksSharingASlug(t *testing.T) {
	s := New(store.Options{Actor: "tester"})
	var old []store.Event
	for range 2 {
		e, err := store.Options{Actor: "tester"}.Created(store.NewTask{Slug: "x", Title: "T", Initial: "todo"}, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		s.logs[e.ID] = []store.Event{e}
		old = append(old, e)
	}
	storetest.OldSharedSlug(t, s, "x", old[0].ID, old[1].ID)
}
