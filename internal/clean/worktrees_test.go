package clean

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/git"
)

func refs(t *testing.T, dir string) string {
	t.Helper()
	return sh(t, dir, "for-each-ref", "--format=%(refname) %(objectname)")
}

// AC1
func TestPreviewChangesNothingAndListsEverything(t *testing.T) {
	f := newFx(t)
	a := f.task("a", "merged")
	f.branchOnly("b", "merged")
	f.task("c", "open")
	before := refs(t, f.main)
	rep := f.run(Options{})
	if rep.Applied || refs(t, f.main) != before || !exists(a) {
		t.Fatalf("preview changed something: %v", rep)
	}
	wantItem(t, rep, KindWorktree, "a", ActionRemove, "")
	wantItem(t, rep, KindBranch, "task/a", ActionRemove, "")
	wantItem(t, rep, KindBranch, "task/b", ActionRemove, "")
	wantItem(t, rep, KindWorktree, "c", ActionKeep, "task-open")
	if it := find(t, rep, KindWorktree, "a"); it.Proof != "ancestor" || it.Tip == "" {
		t.Fatalf("item: %+v", it)
	}
}

// AC2
func TestAncestorProofRemovesWorktreeAndBranch(t *testing.T) {
	f := newFx(t)
	a := f.task("a", "merged")
	f.commit(a, "x.go")
	f.land("task/a")
	rep := f.run(Options{Apply: true})
	wantItem(t, rep, KindWorktree, "a", ActionRemoved, "")
	wantItem(t, rep, KindBranch, "task/a", ActionRemoved, "")
	if exists(a) || f.branchTip("task/a") != "" {
		t.Fatal("worktree or branch survived")
	}
}

// AC3
func TestSquashMergeNeedsForgeProof(t *testing.T) {
	setup := func(t *testing.T, pr forge.PullRequest) (*fx, string) {
		t.Helper()
		f := newFx(t)
		a := f.task("s", "merged")
		tip := f.commit(a, "x.go")
		pr.Number, pr.State = 1, forge.StateMerged
		if pr.Head == "" {
			pr.Head = "task/s"
		}
		if pr.Base == "" {
			pr.Base = "main"
		}
		if pr.HeadSHA == "" {
			pr.HeadSHA = tip
		}
		f.forge.PRs = []forge.PullRequest{pr}
		return f, a
	}
	t.Run("offline kept", func(t *testing.T) {
		f, a := setup(t, forge.PullRequest{})
		rep := f.run(Options{Apply: true})
		wantItem(t, rep, KindWorktree, "s", ActionKept, "unproven")
		if !exists(a) {
			t.Fatal("removed offline")
		}
	})
	t.Run("online match removed", func(t *testing.T) {
		f, a := setup(t, forge.PullRequest{})
		rep := f.run(Options{Apply: true, Online: true})
		if it := wantItem(t, rep, KindWorktree, "s", ActionRemoved, ""); it.Proof != "forge" {
			t.Fatalf("proof %q", it.Proof)
		}
		wantItem(t, rep, KindBranch, "task/s", ActionRemoved, "")
		if exists(a) || f.branchTip("task/s") != "" {
			t.Fatal("survived")
		}
	})
	t.Run("other head kept", func(t *testing.T) {
		f, _ := setup(t, forge.PullRequest{HeadSHA: strings.Repeat("a", 40)})
		wantItem(t, f.run(Options{Online: true}), KindWorktree, "s", ActionKeep, "unproven")
	})
	t.Run("other base kept", func(t *testing.T) {
		f, _ := setup(t, forge.PullRequest{Base: "develop"})
		wantItem(t, f.run(Options{Online: true}), KindWorktree, "s", ActionKeep, "unproven")
	})
	t.Run("forge error is an error", func(t *testing.T) {
		f, _ := setup(t, forge.PullRequest{})
		f.forge.Err = os.ErrDeadlineExceeded
		if _, err := Run(bg, f.input(Options{Online: true})); err == nil {
			t.Fatal("want error")
		}
	})
}

// AC4
func TestRecordedProofKeepsBranch(t *testing.T) {
	f := newFx(t)
	a := f.task("r", "merged")
	tip := f.commit(a, "x.go")
	f.setMerged("r", tip)
	sh(t, f.main, "merge", "-q", "--ff-only", "task/r") // merged into local HEAD only
	rep := f.run(Options{Apply: true})
	if it := wantItem(t, rep, KindWorktree, "r", ActionRemoved, ""); it.Proof != "recorded" {
		t.Fatalf("proof %q", it.Proof)
	}
	wantItem(t, rep, KindBranch, "task/r", ActionKept, "branch-unproven")
	if exists(a) || f.branchTip("task/r") != tip {
		t.Fatal("worktree should go and branch stay")
	}
}

// AC5
func TestOpenTaskIsKept(t *testing.T) {
	f := newFx(t)
	a := f.task("o", "open")
	rep := f.run(Options{Apply: true})
	it := wantItem(t, rep, KindWorktree, "o", ActionKept, "task-open")
	if !strings.Contains(it.Message, "merged") || !exists(a) {
		t.Fatalf("%+v", it)
	}
}

// AC6
func TestGuardsKeepWithOwnReason(t *testing.T) {
	cases := []struct {
		name   string
		opts   Options
		reason string
		setup  func(t *testing.T, f *fx, dir string)
	}{
		{"dirty", Options{}, "dirty", func(_ *testing.T, f *fx, dir string) { f.write(filepath.Join(dir, "new.txt"), "x") }},
		{"locked", Options{}, "locked", func(t *testing.T, f *fx, dir string) {
			t.Helper()
			sh(t, f.main, "worktree", "lock", dir)
		}},
		{"busy", Options{}, "busy", func(t *testing.T, _ *fx, dir string) {
			t.Helper()
			gd := sh(t, dir, "rev-parse", "--absolute-git-dir")
			if err := os.Mkdir(filepath.Join(gd, "rebase-merge"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"recent", Options{MinAge: 24 * time.Hour}, "recent", func(*testing.T, *fx, string) {}},
		{"keep", Options{Keep: []string{"task/g"}}, "keep", func(*testing.T, *fx, string) {}},
		{"git-refused", Options{}, "git-refused", func(t *testing.T, f *fx, dir string) {
			t.Helper()
			sub := filepath.Join(filepath.Dir(f.main), "sub")
			sh(t, filepath.Dir(f.main), "init", "-q", "-b", "main", sub)
			sh(t, sub, "commit", "-q", "--allow-empty", "-m", "s")
			sh(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
			sh(t, dir, "commit", "-q", "-m", "sub")
			f.land("task/g")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFx(t)
			dir := f.task("g", "merged")
			c.setup(t, f, dir)
			c.opts.Apply = true
			rep := f.run(c.opts)
			wantItem(t, rep, KindWorktree, "g", ActionKept, c.reason)
			if !exists(dir) || f.branchTip("task/g") == "" {
				t.Fatal("worktree or branch was removed")
			}
			for _, it := range rep.Items {
				if it.Kind == KindBranch {
					t.Fatalf("branch item for a kept worktree: %+v", it)
				}
			}
		})
	}
}

// AC7
func TestIgnoredFiles(t *testing.T) {
	setup := func(t *testing.T, file string) (*fx, string) {
		t.Helper()
		f := newFx(t)
		f.write(filepath.Join(f.main, ".gitignore"), ".env\ntarget/\n")
		sh(t, f.main, "add", ".gitignore")
		sh(t, f.main, "commit", "-q", "-m", "ignore")
		sh(t, f.main, "push", "-q", "origin", "main")
		dir := f.task("i", "merged")
		f.write(filepath.Join(dir, file), "data")
		return f, dir
	}
	t.Run("disposable removed", func(t *testing.T) {
		f, dir := setup(t, "target/debug/x.o")
		wantItem(t, f.run(Options{Apply: true, Disposable: []string{"target/"}}), KindWorktree, "i", ActionRemoved, "")
		if exists(dir) {
			t.Fatal("kept")
		}
	})
	t.Run("unlisted kept with path", func(t *testing.T) {
		f, dir := setup(t, ".env")
		it := wantItem(t, f.run(Options{Apply: true, Disposable: []string{"target/"}}), KindWorktree, "i", ActionKept, "ignored-files")
		if len(it.Ignored) != 1 || it.Ignored[0].Path != ".env" || it.Ignored[0].Bytes != 4 || !exists(dir) {
			t.Fatalf("%+v", it)
		}
	})
	t.Run("include-ignored removes", func(t *testing.T) {
		f, dir := setup(t, ".env")
		wantItem(t, f.run(Options{Apply: true, IncludeIgnored: true}), KindWorktree, "i", ActionRemoved, "")
		if exists(dir) {
			t.Fatal("kept")
		}
	})
}

// AC8
func TestNeverRemoved(t *testing.T) {
	f := newFx(t)
	f.task("t", "open")
	stranger := filepath.Join(f.wtRoot, "stranger")
	sh(t, f.main, "worktree", "add", "-q", "-b", "feature/x", stranger, "main")
	detached := filepath.Join(f.wtRoot, "detached")
	sh(t, f.main, "worktree", "add", "-q", "--detach", detached, "main")
	// the default branch checked out in a linked worktree, main checkout elsewhere
	sh(t, f.main, "checkout", "-q", "-b", "other")
	onMain := filepath.Join(f.wtRoot, "onmain")
	sh(t, f.main, "worktree", "add", "-q", onMain, "main")
	rep := f.run(Options{Apply: true})
	wantItem(t, rep, KindWorktree, stranger, ActionKept, "not-rig-task")
	wantItem(t, rep, KindWorktree, detached, ActionKept, "detached")
	wantItem(t, rep, KindWorktree, onMain, ActionKept, "default-branch")
	for _, p := range []string{stranger, detached, onMain} {
		if !exists(p) {
			t.Fatalf("%s removed", p)
		}
	}
	if f.branchTip("feature/x") == "" || f.branchTip("main") == "" {
		t.Fatal("branch removed")
	}
}

func TestCurrentCheckoutIsKept(t *testing.T) {
	f := newFx(t)
	a := f.task("cur", "merged")
	in := f.input(Options{Apply: true})
	in.Current = filepath.Join(a, "sub", "dir")
	rep, err := Run(bg, in)
	if err != nil {
		t.Fatal(err)
	}
	wantItem(t, rep, KindWorktree, "cur", ActionKept, "current-checkout")
}

// AC9
func TestRaceBranchMovesBeforeBranchDelete(t *testing.T) {
	move := func(f *fx) func(Item) {
		return func(it Item) {
			if it.Kind == KindBranch {
				sh(t, f.main, "commit", "-q", "--allow-empty", "-m", "moved")
				sh(t, f.main, "branch", "-f", it.Branch, "main")
			}
		}
	}
	t.Run("branch only", func(t *testing.T) {
		f := newFx(t)
		f.branchOnly("m", "merged")
		in := f.input(Options{Apply: true})
		in.Hook = move(f)
		rep, err := Run(bg, in)
		if err != nil {
			t.Fatal(err)
		}
		wantItem(t, rep, KindBranch, "task/m", ActionKept, "moved")
	})
	t.Run("worktree already gone", func(t *testing.T) {
		f := newFx(t)
		dir := f.task("m", "merged")
		in := f.input(Options{Apply: true})
		in.Hook = move(f)
		rep, err := Run(bg, in)
		if err != nil {
			t.Fatal(err)
		}
		wantItem(t, rep, KindWorktree, "m", ActionRemoved, "")
		wantItem(t, rep, KindBranch, "task/m", ActionKept, "moved")
		if exists(dir) || f.branchTip("task/m") == "" {
			t.Fatal("worktree should be gone and branch still there")
		}
	})
}

func TestRaceChangeBeforeWorktreeRemoval(t *testing.T) {
	run := func(t *testing.T, hook func(f *fx, it Item)) (*Report, string) {
		t.Helper()
		f := newFx(t)
		dir := f.task("w", "merged")
		in := f.input(Options{Apply: true})
		in.Hook = func(it Item) {
			if it.Kind == KindWorktree {
				hook(f, it)
			}
		}
		rep, err := Run(bg, in)
		if err != nil {
			t.Fatal(err)
		}
		if !exists(dir) {
			t.Fatal("worktree was removed")
		}
		return rep, dir
	}
	t.Run("file appears", func(t *testing.T) {
		rep, _ := run(t, func(f *fx, it Item) { f.write(filepath.Join(it.Path, "late.txt"), "x") })
		wantItem(t, rep, KindWorktree, "w", ActionKept, "dirty")
	})
	t.Run("branch moves", func(t *testing.T) {
		rep, _ := run(t, func(f *fx, it Item) { f.commit(it.Path, "late.go") })
		wantItem(t, rep, KindWorktree, "w", ActionKept, "moved")
	})
	t.Run("rebase starts", func(t *testing.T) {
		rep, _ := run(t, func(_ *fx, it Item) {
			gd := sh(t, it.Path, "rev-parse", "--absolute-git-dir")
			_ = os.Mkdir(filepath.Join(gd, "rebase-merge"), 0o755)
		})
		wantItem(t, rep, KindWorktree, "w", ActionKept, "busy")
	})
}

// AC10
func TestDroppedTask(t *testing.T) {
	f := newFx(t)
	a := f.task("d", "dropped")
	f.commit(a, "x.go")
	rep := f.run(Options{Apply: true})
	wantItem(t, rep, KindWorktree, "d", ActionKept, "dropped")
	if !exists(a) {
		t.Fatal("removed without the option")
	}
	rep = f.run(Options{Apply: true, Dropped: true})
	it := wantItem(t, rep, KindWorktree, "d", ActionRemoved, "")
	if it.Proof != "dropped" || it.Unlanded == nil || *it.Unlanded != 1 {
		t.Fatalf("%+v", it)
	}
	wantItem(t, rep, KindBranch, "task/d", ActionRemoved, "")
}

// AC11
func TestPrunable(t *testing.T) {
	list := func(f *fx) int {
		wts, _ := git.Repo{Dir: f.main}.Worktrees(bg)
		return len(wts)
	}
	t.Run("rig task entry pruned", func(t *testing.T) {
		f := newFx(t)
		dir := f.task("p", "open")
		_ = os.RemoveAll(dir)
		rep := f.run(Options{})
		wantItem(t, rep, KindPrunable, dir, ActionRemove, "")
		if list(f) != 2 {
			t.Fatal("preview pruned")
		}
		wantItem(t, f.run(Options{Apply: true}), KindPrunable, dir, ActionRemoved, "")
		if list(f) != 1 || f.branchTip("task/p") == "" {
			t.Fatal("entry should be gone and branch kept")
		}
	})
	t.Run("stranger blocks everything", func(t *testing.T) {
		f := newFx(t)
		dir := f.task("p", "open")
		other := filepath.Join(f.wtRoot, "other")
		sh(t, f.main, "worktree", "add", "-q", "-b", "feature/o", other, "main")
		_ = os.RemoveAll(dir)
		_ = os.RemoveAll(other)
		rep := f.run(Options{Apply: true})
		wantItem(t, rep, KindPrunable, dir, ActionKept, "prune-blocked")
		it := wantItem(t, rep, KindPrunable, other, ActionKept, "prune-blocked")
		if !strings.Contains(it.Message, "feature/o") || list(f) != 3 {
			t.Fatalf("%+v", it)
		}
	})
	t.Run("locked entry is never pruned", func(t *testing.T) {
		f := newFx(t)
		dir := f.task("p", "open")
		other := f.task("q", "merged")
		sh(t, f.main, "worktree", "lock", other)
		_ = os.RemoveAll(dir)
		_ = os.RemoveAll(other)
		rep := f.run(Options{Apply: true})
		// git does not report a locked entry as prunable; it stays a locked worktree.
		wantItem(t, rep, KindWorktree, other, ActionKept, "locked")
		wantItem(t, rep, KindPrunable, dir, ActionRemoved, "")
		if list(f) != 2 {
			t.Fatal("locked entry was pruned")
		}
	})
	t.Run("single target never prunes", func(t *testing.T) {
		f := newFx(t)
		dir := f.task("p", "open")
		f.task("q", "merged")
		_ = os.RemoveAll(dir)
		rep := f.run(Options{Apply: true, Branch: "task/q"})
		wantItem(t, rep, KindWorktree, "q", ActionRemoved, "")
		if list(f) != 2 {
			t.Fatal("pruned in a single-target run")
		}
	})
}

// AC14
func TestSingleTarget(t *testing.T) {
	f := newFx(t)
	a := f.task("one", "merged")
	tip := f.commit(a, "x.go")
	b := f.task("two", "merged")
	f.forge.PRs = []forge.PullRequest{{Number: 1, State: forge.StateMerged, Head: "task/one", Base: "main", HeadSHA: tip}}
	before := refs(t, f.main)
	rep := f.run(Options{Apply: true, Online: true, Branch: "task/one", SHA: strings.Repeat("0", 40)})
	if !rep.TargetKept || refs(t, f.main) != before || !exists(a) {
		t.Fatalf("wrong sha: %+v", rep.Items)
	}
	wantItem(t, rep, KindWorktree, "one", ActionKept, "moved")
	rep = f.run(Options{Apply: true, Online: true, Branch: "task/one", SHA: tip})
	if rep.TargetKept || rep.Failed {
		t.Fatalf("%+v", rep.Items)
	}
	if exists(a) || f.branchTip("task/one") != "" || !exists(b) || f.branchTip("task/two") == "" {
		t.Fatal("must remove exactly the target")
	}
	if len(rep.Items) != 2 {
		t.Fatalf("items: %+v", rep.Items)
	}
}

func TestSingleTargetNotFoundIsKept(t *testing.T) {
	f := newFx(t)
	f.task("one", "merged")
	if rep := f.run(Options{Branch: "task/nope"}); !rep.TargetKept {
		t.Fatal("missing target should count as kept")
	}
}

// AC15
func TestOtherRepositoryIsNeverConsidered(t *testing.T) {
	f := newFx(t)
	f.task("mine", "merged")
	other := filepath.Join(filepath.Dir(f.main), "other")
	sh(t, filepath.Dir(f.main), "init", "-q", "-b", "main", other)
	sh(t, other, "commit", "-q", "--allow-empty", "-m", "o")
	foreign := filepath.Join(f.wtRoot, "foreign")
	sh(t, other, "worktree", "add", "-q", "-b", "task/foreign", foreign, "main")
	f.tasks = append(f.tasks, Task{Slug: "foreign", Branch: "task/foreign", State: "merged"})
	rep := f.run(Options{Apply: true})
	for _, it := range rep.Items {
		if it.Branch == "task/foreign" || it.Path == foreign {
			t.Fatalf("considered: %+v", it)
		}
	}
	if !exists(foreign) {
		t.Fatal("foreign worktree removed")
	}
}

// AC16
func TestShowUntrackedFilesNoStillDirty(t *testing.T) {
	f := newFx(t)
	dir := f.task("u", "merged")
	sh(t, f.main, "config", "status.showUntrackedFiles", "no")
	f.write(filepath.Join(dir, "new.txt"), "x")
	wantItem(t, f.run(Options{Apply: true}), KindWorktree, "u", ActionKept, "dirty")
}

// AC17
func TestBranchOfKeptWorktreeIsNeverDeleted(t *testing.T) {
	f := newFx(t)
	dir := f.task("k", "merged")
	f.write(filepath.Join(dir, "new.txt"), "x")
	f.run(Options{Apply: true})
	if f.branchTip("task/k") == "" {
		t.Fatal("branch of a kept worktree was deleted")
	}
}

func TestBranchCheckedOutInMainCheckoutIsNeverDeleted(t *testing.T) {
	f := newFx(t)
	sh(t, f.main, "checkout", "-q", "-b", "task/m")
	f.tasks = append(f.tasks, Task{Slug: "m", Branch: "task/m", State: "merged"})
	rep := f.run(Options{Apply: true})
	wantItem(t, rep, KindBranch, "task/m", ActionKept, "checked-out")
	if f.branchTip("task/m") == "" {
		t.Fatal("deleted")
	}
}

func TestBranchCheckedOutElsewhereAtDeleteTimeIsKept(t *testing.T) {
	f := newFx(t)
	f.branchOnly("e", "merged")
	in := f.input(Options{Apply: true})
	in.Hook = func(it Item) {
		if it.Kind == KindBranch {
			sh(t, f.main, "worktree", "add", "-q", filepath.Join(f.wtRoot, "sneaky"), it.Branch)
		}
	}
	rep, err := Run(bg, in)
	if err != nil {
		t.Fatal(err)
	}
	wantItem(t, rep, KindBranch, "task/e", ActionKept, "checked-out")
}

func TestNoDefaultBranchIsAnError(t *testing.T) {
	f := newFx(t)
	in := f.input(Options{})
	in.Default = ""
	if _, err := Run(bg, in); !errors.Is(err, ErrNoDefault) {
		t.Fatalf("err = %v", err)
	}
}

// AC13
func TestOpenFilesGuard(t *testing.T) {
	failing := func(context.Context) ([]byte, error) { return nil, os.ErrNotExist }
	for name, fn := range map[string]func(context.Context) ([]byte, error){
		"failing": failing,
		"timeout": func(context.Context) ([]byte, error) { return nil, context.DeadlineExceeded },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFx(t)
			dir := f.task("l", "merged")
			in := f.input(Options{Apply: true})
			in.Lsof = fn
			rep, err := Run(bg, in)
			if err != nil {
				t.Fatal(err)
			}
			wantItem(t, rep, KindWorktree, "l", ActionKept, "open-files-unknown")
			if rep.Checks.OpenFiles != "unavailable" || !exists(dir) {
				t.Fatalf("%+v %v", rep.Checks, exists(dir))
			}
			in = f.input(Options{Apply: true, NoOpenFiles: true})
			in.Lsof = fn
			rep, _ = Run(bg, in)
			wantItem(t, rep, KindWorktree, "l", ActionRemoved, "")
			if rep.Checks.OpenFiles != "skipped" {
				t.Fatalf("%+v", rep.Checks)
			}
		})
	}
	t.Run("open file under a worktree", func(t *testing.T) {
		f := newFx(t)
		dir := f.task("l", "merged")
		in := f.input(Options{Apply: true})
		in.Lsof = func(context.Context) ([]byte, error) { return []byte("p1\nfcwd\nn" + dir + "/src/a.go\n"), nil }
		rep, _ := Run(bg, in)
		wantItem(t, rep, KindWorktree, "l", ActionKept, "open-files")
	})
}
