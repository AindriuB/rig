package gitref

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
)

// The three objects behind one ref, as revisions of the ref.
var corruptTargets = []struct{ name, rev string }{
	{"commit", ""},
	{"tree", "^{tree}"},
	{"blob", ":" + LogFile},
}

// The kinds of damage, to the bytes of a loose object file.
var corruptDamage = []struct {
	name string
	do   func([]byte) []byte
}{
	{"emptied", func([]byte) []byte { return nil }},
	{"cut", func(b []byte) []byte { return b[:len(b)/2] }},
	{"garbage", func([]byte) []byte { return []byte("not a git object") }},
	{"changed", func(b []byte) []byte { b[len(b)/2] ^= 0xff; return b }},
}

// corruptFile rewrites a read-only git file and returns what it now holds.
func corruptFile(t *testing.T, path string, do func([]byte) []byte) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	b = do(b)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return b
}

// corruptLoose damages the loose object rev names and returns a check that the
// file still holds the damaged bytes.
func corruptLoose(t *testing.T, repo git.Repo, rev string, do func([]byte) []byte) func() {
	t.Helper()
	oid := gitc(t, repo.Dir, "rev-parse", rev)
	path := filepath.Join(repo.Dir, ".git", "objects", oid[:2], oid[2:])
	left := corruptFile(t, path, do)
	return func() {
		t.Helper()
		if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, left) {
			t.Fatalf("damaged object changed: %v", err)
		}
	}
}

type corruptStore struct {
	*Store
	named []string
}

func newCorruptStore(repo git.Repo) *corruptStore {
	c := &corruptStore{}
	c.Store = newStore(repo, store.Options{Actor: "tester", Damaged: func(ref string) { c.named = append(c.named, ref) }})
	return c
}

// storeWorksWithout checks that the logs of bad are left out and reported and
// that the other tasks can be listed, read, created and updated.
func storeWorksWithout(t *testing.T, s *corruptStore, good, bad []store.Task) {
	t.Helper()
	want := []string{}
	for _, g := range good {
		want = append(want, g.ID)
	}
	listed := func() []string {
		t.Helper()
		tasks, err := s.Tasks(ctx, store.TaskFilter{})
		if err != nil {
			t.Fatalf("Tasks: %v", err)
		}
		ids := []string{}
		for _, task := range tasks {
			ids = append(ids, task.ID)
		}
		slices.Sort(ids)
		return ids
	}
	slices.Sort(want)
	if got := listed(); !slices.Equal(got, want) {
		t.Fatalf("Tasks = %v, want %v", got, want)
	}
	for _, b := range bad {
		if !slices.Contains(s.named, TasksPrefix+b.ID) {
			t.Fatalf("%s not reported: %v", b.ID, s.named)
		}
		_, err := s.Task(ctx, b.ID)
		if err == nil || errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "cannot be read") {
			t.Fatalf("Task(corrupt) = %v", err)
		}
	}
	if _, err := s.Task(ctx, good[0].ID); err != nil {
		t.Fatalf("Task: %v", err)
	}
	if _, err := s.Update(ctx, good[0].ID, func(store.Task, []store.Finding) ([]store.Event, error) {
		return []store.Event{countEvent(t)}, nil
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	created, err := s.CreateTask(ctx, store.NewTask{Slug: "after", Initial: "todo"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	want = append(want, created.ID)
	slices.Sort(want)
	if got := listed(); !slices.Equal(got, want) {
		t.Fatalf("Tasks after create = %v, want %v", got, want)
	}
}

// AC1, AC3, AC9.
func TestCorruptObjectLeavesOneTaskOut(t *testing.T) {
	for _, target := range corruptTargets {
		for _, damage := range corruptDamage {
			t.Run(target.name+"/"+damage.name, func(t *testing.T) {
				repo := newRepo(t)
				s := newCorruptStore(repo)
				before, bad, after := newTask(t, s, "before"), newTask(t, s, "bad"), newTask(t, s, "after-bad")
				ref := TasksPrefix + bad.ID
				refs := gitc(t, repo.Dir, "for-each-ref", "--format=%(objectname) %(refname)", ref)
				unchanged := corruptLoose(t, repo, ref+target.rev, damage.do)

				storeWorksWithout(t, s, []store.Task{before, after}, []store.Task{bad})

				unchanged()
				if got := gitc(t, repo.Dir, "for-each-ref", "--format=%(objectname) %(refname)", ref); got != refs {
					t.Fatalf("ref changed: %s -> %s", refs, got)
				}
			})
		}
	}
}

// AC2: two corrupt logs that are not next to each other in ref order.
func TestCorruptObjectTwoLogsApart(t *testing.T) {
	repo := newRepo(t)
	s := newCorruptStore(repo)
	var tasks []store.Task
	for i := range 5 {
		tasks = append(tasks, newTask(t, s, "task-"+strconv.Itoa(i)))
	}
	slices.SortFunc(tasks, func(a, b store.Task) int { return strings.Compare(a.ID, b.ID) })
	corruptLoose(t, repo, TasksPrefix+tasks[1].ID, corruptDamage[0].do)
	corruptLoose(t, repo, TasksPrefix+tasks[3].ID+":"+LogFile, corruptDamage[1].do)

	storeWorksWithout(t, s, []store.Task{tasks[0], tasks[2], tasks[4]}, []store.Task{tasks[1], tasks[3]})
}

// AC2: a commit that is corrupt inside a pack.
func TestCorruptObjectInPack(t *testing.T) {
	repo := newRepo(t)
	s := newCorruptStore(repo)
	before, bad, after := newTask(t, s, "before"), newTask(t, s, "bad"), newTask(t, s, "after-bad")
	oid := gitc(t, repo.Dir, "rev-parse", TasksPrefix+bad.ID)
	gitc(t, repo.Dir, "repack", "-a", "-d", "-f", "-q", "--window=0")
	gitc(t, repo.Dir, "prune-packed")
	idx, err := filepath.Glob(filepath.Join(repo.Dir, ".git", "objects", "pack", "*.idx"))
	if err != nil || len(idx) != 1 {
		t.Fatalf("packs = %v, %v", idx, err)
	}
	offset, size := 0, 0
	for _, line := range strings.Split(gitc(t, repo.Dir, "verify-pack", "-v", idx[0]), "\n") {
		// <oid> <type> <size> <size-in-pack> <offset>
		if f := strings.Fields(line); len(f) == 5 && f[0] == oid {
			size, _ = strconv.Atoi(f[3])
			offset, _ = strconv.Atoi(f[4])
		}
	}
	if offset == 0 || size < 20 {
		t.Fatalf("commit not found in pack: offset %d, size %d", offset, size)
	}
	corruptFile(t, strings.TrimSuffix(idx[0], ".idx")+".pack", func(b []byte) []byte {
		for i := offset + size/2; i < offset+size/2+4; i++ {
			b[i] ^= 0xff
		}
		return b
	})

	storeWorksWithout(t, s, []store.Task{before, after}, []store.Task{bad})
}

// AC4: a cursor from before the damage holds the corrupt log where it was.
func TestCorruptObjectFeedHoldsLog(t *testing.T) {
	for _, target := range corruptTargets {
		t.Run(target.name, func(t *testing.T) {
			repo := newRepo(t)
			s := newCorruptStore(repo)
			good, bad := newTask(t, s, "good"), newTask(t, s, "bad")
			res, err := s.Feed(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			cur, ref := res.Next, TasksPrefix+bad.ID
			for _, id := range []string{bad.ID, good.ID} {
				if _, err := s.AddNote(ctx, store.Note{Task: id, Kind: "n", Text: "x"}); err != nil {
					t.Fatal(err)
				}
			}
			corruptLoose(t, repo, ref+target.rev, corruptDamage[1].do)

			res, err = s.Feed(ctx, cur)
			if err != nil {
				t.Fatalf("Feed: %v", err)
			}
			if len(res.Items) != 1 || res.Items[0].Task.ID != good.ID {
				t.Fatalf("items = %+v", res.Items)
			}
			if len(res.Held) != 1 || res.Held[0].Name != bad.ID || res.Held[0].Skipped != 1 {
				t.Fatalf("held = %+v", res.Held)
			}
			if res.Next.Logs[ref] != cur.Logs[ref] {
				t.Fatalf("held cursor entry moved: %+v -> %+v", cur.Logs[ref], res.Next.Logs[ref])
			}
			base, err := s.Feed(ctx, nil)
			if err != nil || len(base.Held) != 1 {
				t.Fatalf("baseline: %+v, %v", base.Held, err)
			}
			// Nothing before a corrupt tip commit can be reached.
			if _, ok := base.Next.Logs[ref]; ok && target.name == "commit" {
				t.Fatalf("baseline entry = %+v", base.Next.Logs[ref])
			}
		})
	}
}

// AC4: a baseline gives a corrupt log of one commit no entry.
func TestCorruptObjectFeedBaseline(t *testing.T) {
	for _, target := range corruptTargets {
		t.Run(target.name, func(t *testing.T) {
			repo := newRepo(t)
			s := newCorruptStore(repo)
			good, bad := newTask(t, s, "good"), newTask(t, s, "bad")
			corruptLoose(t, repo, TasksPrefix+bad.ID+target.rev, corruptDamage[0].do)

			res, err := s.Feed(ctx, nil)
			if err != nil {
				t.Fatalf("Feed: %v", err)
			}
			if _, ok := res.Next.Logs[TasksPrefix+bad.ID]; ok {
				t.Fatalf("baseline entry = %+v", res.Next.Logs[TasksPrefix+bad.ID])
			}
			if _, ok := res.Next.Logs[TasksPrefix+good.ID]; !ok || len(res.Held) != 1 {
				t.Fatalf("next %+v, held %+v", res.Next.Logs, res.Held)
			}
		})
	}
}

// AC7: the message for a corrupt notes log names the object.
func TestCorruptObjectNotesLog(t *testing.T) {
	for _, target := range corruptTargets {
		t.Run(target.name, func(t *testing.T) {
			repo := newRepo(t)
			s := newCorruptStore(repo)
			if _, err := s.AddNote(ctx, store.Note{Kind: "n", Text: "x"}); err != nil {
				t.Fatal(err)
			}
			oid := gitc(t, repo.Dir, "rev-parse", NotesRef+target.rev)
			corruptLoose(t, repo, NotesRef+target.rev, corruptDamage[1].do)

			_, err := s.AddNote(ctx, store.Note{Kind: "n", Text: "y"})
			if err == nil || !strings.Contains(err.Error(), "fatal:") || !strings.Contains(err.Error(), oid) {
				t.Fatalf("AddNote = %v, want git's message naming %s", err, oid)
			}
		})
	}
}
