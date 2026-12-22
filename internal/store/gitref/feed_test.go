package gitref

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
)

// specLog records the specs of each ReadBlobs call.
type specLog struct {
	git.Repo
	calls [][]string
}

func (c *specLog) ReadBlobs(ctx context.Context, specs []string) ([]git.Blob, error) {
	c.calls = append(c.calls, specs)
	return c.Repo.ReadBlobs(ctx, specs)
}

func TestFeedReadsOnlyChangedRefs(t *testing.T) {
	repo := newRepo(t)
	opts := store.Options{Actor: "tester"}
	w := newStore(repo, opts)
	a, err := w.CreateTask(ctx, store.NewTask{Slug: "a", Initial: "todo"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := w.CreateTask(ctx, store.NewTask{Slug: "b", Initial: "todo"})
	if err != nil {
		t.Fatal(err)
	}
	sl := &specLog{Repo: repo}
	s := newStore(sl, opts)

	res, err := s.Feed(ctx, nil)
	if err != nil || len(res.Items) != 0 || len(res.Next.Logs) != 2 {
		t.Fatalf("baseline: %+v, %v", res, err)
	}
	sl.calls = nil
	res, err = s.Feed(ctx, res.Next)
	if err != nil || len(res.Items) != 0 || len(sl.calls) != 0 {
		t.Fatalf("nothing changed: items %d, cat-file calls %d, %v", len(res.Items), len(sl.calls), err)
	}
	cur := res.Next
	if _, err := w.AddNote(ctx, store.Note{Task: a.ID, Kind: "n", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	res, err = s.Feed(ctx, cur)
	if err != nil || len(res.Items) != 1 || res.Items[0].Task == nil || res.Items[0].Task.ID != a.ID {
		t.Fatalf("one changed: %+v, %v", res, err)
	}
	if len(sl.calls) != 1 || len(sl.calls[0]) != 1 || sl.calls[0][0][:len(res.Next.Logs[TasksPrefix+a.ID].Tip)] != res.Next.Logs[TasksPrefix+a.ID].Tip {
		t.Fatalf("cat-file calls = %v", sl.calls)
	}
	_ = b
}

func TestFeedHoldsLogWithUnreadableLines(t *testing.T) {
	repo := newRepo(t)
	opts := store.Options{Actor: "tester"}
	s := newStore(repo, opts)
	bad, err := s.CreateTask(ctx, store.NewTask{Slug: "bad", Initial: "todo"})
	if err != nil {
		t.Fatal(err)
	}
	good, _ := s.CreateTask(ctx, store.NewTask{Slug: "good", Initial: "todo"})
	res, _ := s.Feed(ctx, store.NewCursor())
	cur := res.Next
	ref := TasksPrefix + bad.ID
	tip, _, _ := repo.ResolveRef(ctx, ref)
	blobs, _ := repo.ReadBlobs(ctx, []string{tip + ":" + LogFile})
	blob, _ := repo.WriteBlob(ctx, append(append(append([]byte{}, blobs[0].Data...), "junk\n"...), blobs[0].Data...))
	tree, _ := repo.MakeTree(ctx, []git.TreeEntry{{Mode: "100644", Type: "blob", OID: blob, Name: LogFile}})
	commit, err := repo.CommitTree(ctx, tree, []string{tip}, "junk")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateRef(ctx, ref, commit, tip); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddNote(ctx, store.Note{Task: good.ID, Kind: "n", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	res, err = s.Feed(ctx, cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Items[0].Task.ID != good.ID {
		t.Fatalf("items = %+v", res.Items)
	}
	if len(res.Held) != 1 || res.Held[0].Name != "bad" || res.Held[0].Skipped != 1 {
		t.Fatalf("held = %+v", res.Held)
	}
	if res.Next.Logs[ref] != cur.Logs[ref] {
		t.Fatalf("held cursor entry moved: %+v -> %+v", cur.Logs[ref], res.Next.Logs[ref])
	}
}

// appendRaw commits log data for a task: its current log plus extra bytes.
func appendRaw(t *testing.T, repo git.Repo, ref string, build func(old []byte) []byte) {
	t.Helper()
	tip, _, _ := repo.ResolveRef(ctx, ref)
	blobs, _ := repo.ReadBlobs(ctx, []string{tip + ":" + LogFile})
	blob, _ := repo.WriteBlob(ctx, build(blobs[0].Data))
	tree, _ := repo.MakeTree(ctx, []git.TreeEntry{{Mode: "100644", Type: "blob", OID: blob, Name: LogFile}})
	commit, err := repo.CommitTree(ctx, tree, []string{tip}, "raw")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateRef(ctx, ref, commit, tip); err != nil {
		t.Fatal(err)
	}
}

func TestFeedBaselineHoldsUnreadableLog(t *testing.T) {
	repo := newRepo(t)
	s := newStore(repo, store.Options{Actor: "tester"})
	bad, _ := s.CreateTask(ctx, store.NewTask{Slug: "bad", Initial: "todo"})
	good, _ := s.CreateTask(ctx, store.NewTask{Slug: "good", Initial: "todo"})
	ref := TasksPrefix + bad.ID
	n := 0
	tip0, _, _ := repo.ResolveRef(ctx, ref)
	var e1 []byte
	appendRaw(t, repo, ref, func(old []byte) []byte {
		n = len(parseLogEvents(old))
		e1 = old
		return append(append([]byte{}, old...), "junk\n"...)
	})
	// e2 in its own commit, so the walk must pass an unreadable ancestor.
	appendRaw(t, repo, ref, func(old []byte) []byte {
		return append(append([]byte{}, old...), e1...)
	})
	// AC1
	res, err := s.Feed(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Next.Logs[ref].Count; got != n {
		t.Fatalf("baseline Count = %d, want %d", got, n)
	}
	if len(res.Held) != 1 || res.Held[0].Name != "bad" {
		t.Fatalf("held = %+v", res.Held)
	}
	// AC6: the position is the last readable commit, not the current tip.
	if got := res.Next.Logs[ref].Tip; got != tip0 {
		t.Fatalf("baseline Tip = %s, want the last readable commit %s", got, tip0)
	}
	// AC2
	if p := res.Next.Logs[TasksPrefix+good.ID]; p.Count != n || len(res.Items) != 0 {
		t.Fatalf("clean log pos %+v items %d", p, len(res.Items))
	}
	// AC3
	if _, err := s.AddNote(ctx, store.Note{Task: good.ID, Kind: "n", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	res2, err := s.Feed(ctx, res.Next)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Next.Logs[ref] != res.Next.Logs[ref] {
		t.Fatalf("held moved: %+v", res2.Next.Logs[ref])
	}
	if len(res2.Items) != 1 || res2.Items[0].Task.ID != good.ID {
		t.Fatalf("items = %+v", res2.Items)
	}
	if len(res2.Held) != 1 || res2.Held[0].Name != "bad" {
		t.Fatalf("second scan held = %+v", res2.Held)
	}
}

// walkCount counts ReadBlobs and ResolveRef calls.
type walkCount struct {
	git.Repo
	blobs, resolves int
}

func (c *walkCount) ReadBlobs(ctx context.Context, specs []string) ([]git.Blob, error) {
	c.blobs++
	return c.Repo.ReadBlobs(ctx, specs)
}

func (c *walkCount) ResolveRef(ctx context.Context, name string) (string, bool, error) {
	c.resolves++
	return c.Repo.ResolveRef(ctx, name)
}

func TestFeedBaselineWalkIsBatched(t *testing.T) {
	repo := newRepo(t)
	s := newStore(repo, store.Options{Actor: "tester"})
	bad, _ := s.CreateTask(ctx, store.NewTask{Slug: "bad", Initial: "todo"})
	ref := TasksPrefix + bad.ID
	tip0, _, _ := repo.ResolveRef(ctx, ref)
	n := 0
	appendRaw(t, repo, ref, func(old []byte) []byte {
		n = len(parseLogEvents(old))
		return append(append([]byte{}, old...), "junk\n"...)
	})
	for i := 0; i < 99; i++ {
		appendRaw(t, repo, ref, func(old []byte) []byte { return old })
	}
	wc := &walkCount{Repo: repo}
	res, err := newStore(wc, store.Options{Actor: "tester"}).Feed(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := res.Next.Logs[ref]; p.Tip != tip0 || p.Count != n {
		t.Fatalf("pos = %+v, want tip %s count %d", p, tip0, n)
	}
	// The scan's own tip read counts too, so this is within the walk's budget.
	if wc.blobs > 4 || wc.resolves > 2 {
		t.Fatalf("ReadBlobs %d, ResolveRef %d", wc.blobs, wc.resolves)
	}
}

// A log over half of chunkBytes is walked one ancestor per call.
func TestFeedBaselineWalkBoundsChunkBytes(t *testing.T) {
	repo := newRepo(t)
	s := newStore(repo, store.Options{Actor: "tester"})
	bad, _ := s.CreateTask(ctx, store.NewTask{Slug: "bad", Initial: "todo"})
	ref := TasksPrefix + bad.ID
	var big []byte
	appendRaw(t, repo, ref, func(old []byte) []byte {
		for len(big) < 5<<20 {
			big = append(big, old...)
		}
		return big
	})
	tip0, _, _ := repo.ResolveRef(ctx, ref)
	n := len(parseLogEvents(big))
	junked := append(append([]byte{}, big...), "junk\n"...)
	for i := 0; i < 20; i++ {
		appendRaw(t, repo, ref, func([]byte) []byte { return junked })
	}
	sl := &specLog{Repo: repo}
	res, err := newStore(sl, store.Options{Actor: "tester"}).Feed(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := res.Next.Logs[ref]; p.Tip != tip0 || p.Count != n {
		t.Fatalf("pos = %+v, want tip %s count %d", p, tip0, n)
	}
	if len(res.Held) != 1 {
		t.Fatalf("held = %+v", res.Held)
	}
	// The scan's tip read, then one call for each of the 20 ancestors.
	if len(sl.calls) != 21 {
		t.Fatalf("ReadBlobs calls = %d, want 21", len(sl.calls))
	}
	for i, specs := range sl.calls {
		if len(specs) != 1 {
			t.Fatalf("call %d read %d specs, want 1", i, len(specs))
		}
	}
}

func TestFeedBaselineNoReadableAncestorLeavesLogOut(t *testing.T) {
	repo := newRepo(t)
	s := newStore(repo, store.Options{Actor: "tester"})
	bad, _ := s.CreateTask(ctx, store.NewTask{Slug: "bad", Initial: "todo"})
	ref := TasksPrefix + bad.ID
	// Rewrite the only commit's successor chain: the first commit is itself
	// unreadable, so no ancestor is readable.
	tip, _, _ := repo.ResolveRef(ctx, ref)
	blob, _ := repo.WriteBlob(ctx, []byte("junk\n"))
	tree, _ := repo.MakeTree(ctx, []git.TreeEntry{{Mode: "100644", Type: "blob", OID: blob, Name: LogFile}})
	root, err := repo.CommitTree(ctx, tree, nil, "root")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateRef(ctx, ref, root, tip); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, repo, ref, func(old []byte) []byte { return append(append([]byte{}, old...), "junk\n"...) })
	res, err := s.Feed(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.Next.Logs[ref]; ok {
		t.Fatalf("log recorded: %+v", res.Next.Logs[ref])
	}
	if len(res.Held) != 1 || res.Held[0].Name != bad.ID {
		t.Fatalf("held = %+v", res.Held)
	}
}

func parseLogEvents(raw []byte) []store.Event {
	e, _ := parseLog(raw)
	return e
}

func TestFeedInterleavesTasksByTime(t *testing.T) {
	repo := newRepo(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newStore(repo, store.Options{Actor: "tester", Now: func() time.Time { return now }})
	tick := func() { now = now.Add(time.Minute) }
	move := func(id string) {
		tick()
		if _, err := s.Update(ctx, id, func(store.Task, []store.Finding) ([]store.Event, error) {
			e, err := store.NewEvent(store.KindTransition, store.TransitionData{From: "todo", To: "doing"})
			return []store.Event{e}, err
		}); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	a, err := s.CreateTask(ctx, store.NewTask{Slug: "a", Initial: "todo"})
	if err != nil {
		t.Fatal(err)
	}
	tick()
	b, err := s.CreateTask(ctx, store.NewTask{Slug: "b", Initial: "todo"})
	if err != nil {
		t.Fatal(err)
	}
	move(a.ID)
	move(b.ID)
	order := func() string {
		res, err := s.Feed(ctx, store.NewCursor())
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range res.Items {
			out = append(out, it.Task.Slug+":"+string(it.Event.Kind))
		}
		return strings.Join(out, " ")
	}
	want := "a:created b:created a:transition b:transition"
	if got := order(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := order(); got != want {
		t.Fatalf("second call: got %q", got)
	}
}

// A ref with no log.jsonl is held like a log with unreadable lines.
func TestAuditB1FeedHoldsRefWithNoLogFile(t *testing.T) {
	repo := newRepo(t)
	s := newStore(repo, store.Options{Actor: "tester"})
	bad, _ := s.CreateTask(ctx, store.NewTask{Slug: "bad", Initial: "todo"})
	good, _ := s.CreateTask(ctx, store.NewTask{Slug: "good", Initial: "todo"})
	res, err := s.Feed(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	cur := res.Next
	ref := TasksPrefix + bad.ID
	head, _, _ := repo.ResolveRef(ctx, "HEAD")
	tip, _, _ := repo.ResolveRef(ctx, ref)
	if err := repo.UpdateRef(ctx, ref, head, tip); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddNote(ctx, store.Note{Task: good.ID, Kind: "n", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	res, err = s.Feed(ctx, cur)
	if err != nil {
		t.Fatal(err)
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
	if base, err := s.Feed(ctx, nil); err != nil || len(base.Held) != 1 {
		t.Fatalf("baseline: %+v, %v", base.Held, err)
	}
}

// A log whose lines all parse but whose created data does not decode is
// delivered without a task id or slug, and is not held.
func TestAuditB3FeedDeliversUndecodableCreatedInPart(t *testing.T) {
	repo := newRepo(t)
	var named []string
	s := newStore(repo, store.Options{Actor: "tester", Damaged: func(ref string) { named = append(named, ref) }})
	bad, err := s.CreateTask(ctx, store.NewTask{Slug: "bad", Initial: "todo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddNote(ctx, store.Note{Task: bad.ID, Kind: "n", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	ref := TasksPrefix + bad.ID
	appendRaw(t, repo, ref, func(old []byte) []byte {
		return []byte(strings.Replace(string(old), `"slug":"bad"`, `"slug":7`, 1))
	})
	tip, _, _ := repo.ResolveRef(ctx, ref)

	res, err := s.Feed(ctx, store.NewCursor())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 || len(res.Held) != 0 {
		t.Fatalf("items %+v, held %+v", res.Items, res.Held)
	}
	for _, it := range res.Items {
		if it.Task == nil || it.Task.ID != "" || it.Task.Slug != "" {
			t.Fatalf("task = %+v", it.Task)
		}
	}
	if got := res.Next.Logs[ref].Tip; got != tip {
		t.Fatalf("cursor at %s, want the tip %s", got, tip)
	}
	if len(named) != 1 || named[0] != ref {
		t.Fatalf("named = %v", named)
	}
	res, err = s.Feed(ctx, res.Next)
	if err != nil || len(res.Items) != 0 {
		t.Fatalf("second call: %+v, %v", res.Items, err)
	}
}
