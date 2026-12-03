package clean

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var patterns = []string{"target/wt-{n}", "target/wt-{n}-*"}

// bd is a fixture whose main checkout ignores target/.
func bd(t *testing.T, folders ...string) *fx {
	t.Helper()
	f := newFx(t)
	f.write(filepath.Join(f.main, ".gitignore"), "target/\n")
	sh(t, f.main, "add", ".gitignore")
	sh(t, f.main, "commit", "-q", "-m", "ignore")
	sh(t, f.main, "push", "-q", "origin", "main")
	for _, d := range folders {
		f.write(filepath.Join(f.main, "target", d, "out.o"), "object")
	}
	return f
}

// AC12
func TestBuildDirs(t *testing.T) {
	t.Run("orphan removed and sized", func(t *testing.T) {
		f := bd(t, "wt-184")
		rep := f.run(Options{Apply: true, BuildDirs: patterns})
		it := wantItem(t, rep, KindBuildDir, "target/wt-184", ActionRemoved, "")
		if it.Bytes != 6 || rep.FreedBytes != 6 || exists(filepath.Join(f.main, "target", "wt-184")) {
			t.Fatalf("%+v freed=%d", it, rep.FreedBytes)
		}
	})
	t.Run("preview keeps the folder", func(t *testing.T) {
		f := bd(t, "wt-184")
		wantItem(t, f.run(Options{BuildDirs: patterns}), KindBuildDir, "target/wt-184", ActionRemove, "")
		if !exists(filepath.Join(f.main, "target", "wt-184")) {
			t.Fatal("removed in preview")
		}
	})
	t.Run("no key touches nothing", func(t *testing.T) {
		f := bd(t, "wt-184")
		rep := f.run(Options{Apply: true})
		for _, it := range rep.Items {
			if it.Kind == KindBuildDir {
				t.Fatalf("%+v", it)
			}
		}
		if !exists(filepath.Join(f.main, "target", "wt-184")) {
			t.Fatal("removed")
		}
	})
	t.Run("live non-task worktree owns by number", func(t *testing.T) {
		f := bd(t, "wt-201-base")
		sh(t, f.main, "worktree", "add", "-q", "-b", "spike/201-gpui-limits", filepath.Join(f.wtRoot, "spike"), "main")
		wantItem(t, f.run(Options{Apply: true, BuildDirs: patterns}), KindBuildDir, "target/wt-201-base", ActionKept, "owned")
	})
	t.Run("21 is never owned by 214", func(t *testing.T) {
		f := bd(t, "wt-21", "wt-214")
		f.task("214-x", "open")
		rep := f.run(Options{BuildDirs: patterns})
		wantItem(t, rep, KindBuildDir, "target/wt-21", ActionRemove, "")
		wantItem(t, rep, KindBuildDir, "target/wt-214", ActionKeep, "owned")
	})
	t.Run("two worktrees with one number are ambiguous", func(t *testing.T) {
		f := bd(t, "wt-2-foo")
		f.task("2-a", "open")
		sh(t, f.main, "worktree", "add", "-q", "-b", "spike/2-b", filepath.Join(f.wtRoot, "b"), "main")
		wantItem(t, f.run(Options{Apply: true, BuildDirs: patterns}), KindBuildDir, "target/wt-2-foo", ActionKept, "ambiguous")
	})
	t.Run("released only after the worktree is removed", func(t *testing.T) {
		f := bd(t, "wt-7")
		dir := f.task("7-done", "merged")
		rep := f.run(Options{Apply: true, BuildDirs: patterns})
		wantItem(t, rep, KindWorktree, "7-done", ActionRemoved, "")
		wantItem(t, rep, KindBuildDir, "target/wt-7", ActionRemoved, "")
		f2 := bd(t, "wt-7")
		d2 := f2.task("7-done", "merged")
		f2.write(filepath.Join(d2, "new.txt"), "x")
		rep = f2.run(Options{Apply: true, BuildDirs: patterns})
		wantItem(t, rep, KindBuildDir, "target/wt-7", ActionKept, "owned")
		if exists(dir) {
			t.Fatal("first worktree should be gone")
		}
	})
	t.Run("preview agrees with apply on a planned worktree removal", func(t *testing.T) {
		f := bd(t, "wt-7")
		f.task("7-done", "merged")
		rep := f.run(Options{BuildDirs: patterns})
		wantItem(t, rep, KindWorktree, "7-done", ActionRemove, "")
		wantItem(t, rep, KindBuildDir, "target/wt-7", ActionRemove, "")
		f2 := bd(t, "wt-7")
		d2 := f2.task("7-done", "merged")
		f2.write(filepath.Join(d2, "new.txt"), "x")
		wantItem(t, f2.run(Options{BuildDirs: patterns}), KindBuildDir, "target/wt-7", ActionKeep, "owned")
	})
	t.Run("not ignored", func(t *testing.T) {
		f := bd(t)
		f.write(filepath.Join(f.main, "build", "wt-5", "o"), "x")
		wantItem(t, f.run(Options{Apply: true, BuildDirs: []string{"build/wt-{n}"}}), KindBuildDir, "build/wt-5", ActionKept, "not-ignored")
	})
	t.Run("tracked file in ignored folder kept", func(t *testing.T) {
		f := bd(t)
		keep := filepath.Join(f.main, "target", "wt-5", "keep.txt")
		f.write(keep, "x")
		sh(t, f.main, "add", "-f", "target/wt-5/keep.txt")
		sh(t, f.main, "commit", "-q", "-m", "force")
		f.write(keep, "edited")
		wantItem(t, f.run(Options{Apply: true, BuildDirs: patterns}), KindBuildDir, "target/wt-5", ActionKept, "tracked")
		if !exists(keep) {
			t.Fatal("tracked file deleted")
		}
	})
	t.Run("slug placeholder ownership", func(t *testing.T) {
		slugPat := []string{"target/{slug}"}
		f := bd(t, "93-docs-110", "110-x", "orphan")
		f.task("93-docs-110", "open")
		sh(t, f.main, "worktree", "add", "-q", "-b", "spike/110-x", filepath.Join(f.wtRoot, "other"), "main")
		rep := f.run(Options{BuildDirs: slugPat})
		wantItem(t, rep, KindBuildDir, "target/93-docs-110", ActionKeep, "owned")
		wantItem(t, rep, KindBuildDir, "target/110-x", ActionKeep, "owned")
		wantItem(t, rep, KindBuildDir, "target/orphan", ActionRemove, "")
	})
	t.Run("slug owned by folder name alone", func(t *testing.T) {
		f := bd(t, "205-foo", "bar")
		sh(t, f.main, "worktree", "add", "-q", "-b", "feature/bar", filepath.Join(f.wtRoot, "205-foo"), "main")
		rep := f.run(Options{BuildDirs: []string{"target/{slug}"}})
		wantItem(t, rep, KindBuildDir, "target/205-foo", ActionKeep, "owned")
		wantItem(t, rep, KindBuildDir, "target/bar", ActionKeep, "owned")
	})
	t.Run("symlink kept", func(t *testing.T) {
		f := bd(t)
		outside := t.TempDir()
		f.write(filepath.Join(outside, "keep.me"), "x")
		if err := os.MkdirAll(filepath.Join(f.main, "target"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(f.main, "target", "wt-300")); err != nil {
			t.Fatal(err)
		}
		wantItem(t, f.run(Options{Apply: true, BuildDirs: patterns}), KindBuildDir, "target/wt-300", ActionKept, "symlink")
		if !exists(filepath.Join(outside, "keep.me")) {
			t.Fatal("followed the link")
		}
	})
	t.Run("parent symlinked outside the checkout", func(t *testing.T) {
		f := bd(t)
		outside := t.TempDir()
		f.write(filepath.Join(outside, "wt-9", "o"), "x")
		if err := os.Symlink(outside, filepath.Join(f.main, "target")); err != nil {
			t.Fatal(err)
		}
		rep := f.run(Options{Apply: true, BuildDirs: patterns})
		if len(rep.Items) != 0 || !exists(filepath.Join(outside, "wt-9", "o")) {
			t.Fatalf("%+v", rep.Items)
		}
	})
	t.Run("recent", func(t *testing.T) {
		f := bd(t, "wt-184")
		wantItem(t, f.run(Options{MinAge: 24 * time.Hour, BuildDirs: patterns}), KindBuildDir, "target/wt-184", ActionKeep, "recent")
	})
	t.Run("checkout root and dots are never a build folder", func(t *testing.T) {
		f := bd(t, "wt-184")
		rep := f.run(Options{Apply: true, BuildDirs: []string{".", "..", "target/..", "/tmp"}})
		if len(rep.Items) != 0 || !exists(f.main) {
			t.Fatalf("%+v", rep.Items)
		}
	})
	t.Run("holding a worktree is kept", func(t *testing.T) {
		f := bd(t)
		sh(t, f.main, "worktree", "add", "-q", "-b", "spike/x", filepath.Join(f.main, "target", "wt-8"), "main")
		it := find(t, f.run(Options{Apply: true, BuildDirs: patterns}), KindBuildDir, "target/wt-8")
		if it.Action != ActionKept {
			t.Fatalf("%+v", it)
		}
	})
}

// AC13
func TestOpenFileUnderBuildFolder(t *testing.T) {
	f := bd(t, "wt-184")
	dir := filepath.Join(f.main, "target", "wt-184")
	in := f.input(Options{Apply: true, BuildDirs: patterns})
	in.Lsof = func(context.Context) ([]byte, error) { return []byte("n" + dir + "/out.o\n"), nil }
	rep, err := Run(bg, in)
	if err != nil {
		t.Fatal(err)
	}
	wantItem(t, rep, KindBuildDir, "target/wt-184", ActionKept, "open-files")
	if !exists(dir) {
		t.Fatal("removed")
	}
	in.Lsof = func(context.Context) ([]byte, error) { return nil, os.ErrNotExist }
	rep, _ = Run(bg, in)
	wantItem(t, rep, KindBuildDir, "target/wt-184", ActionKept, "open-files-unknown")
}

func TestBuildDirSwappedForSymlinkBeforeRemoval(t *testing.T) {
	f := bd(t, "wt-184")
	dir := filepath.Join(f.main, "target", "wt-184")
	outside := t.TempDir()
	f.write(filepath.Join(outside, "keep.me"), "x")
	in := f.input(Options{Apply: true, BuildDirs: patterns})
	in.Hook = func(it Item) {
		if it.Kind == KindBuildDir {
			_ = os.RemoveAll(dir)
			_ = os.Symlink(outside, dir)
		}
	}
	rep, _ := Run(bg, in)
	wantItem(t, rep, KindBuildDir, "target/wt-184", ActionKept, "symlink")
	if !exists(filepath.Join(outside, "keep.me")) {
		t.Fatal("followed the link")
	}
}

func TestDisposableMatcher(t *testing.T) {
	m := disposableMatcher([]string{"target/", "node_modules/", ".cache/*.tmp", "dist"})
	for path, want := range map[string]bool{
		"target/": true, "target/debug/x.o": true, "node_modules/": true,
		".cache/a.tmp": true, ".cache/sub/a.tmp": false, "dist": true, "dist/": false,
		".env": false, "other/target/": false, "target2/": false,
	} {
		if got := m(path); got != want {
			t.Errorf("%q: got %v want %v", path, got, want)
		}
	}
}

func TestPatternRules(t *testing.T) {
	if compilePattern("/abs") != nil || compilePattern("a/../b") != nil || compilePattern("") != nil {
		t.Fatal("unsafe pattern compiled")
	}
	root := t.TempDir()
	for _, d := range []string{"wt-21", "wt-214x", "wt-3-cr", "other"} {
		_ = os.MkdirAll(filepath.Join(root, "target", d), 0o755)
	}
	got := matches(root, compilePattern("target/wt-{n}"))
	if len(got) != 1 || got[0].rel != "target/wt-21" || got[0].caps[0].val != "21" {
		t.Fatalf("%+v", got)
	}
	got = matches(root, compilePattern("target/wt-{n}-*"))
	if len(got) != 1 || got[0].rel != "target/wt-3-cr" {
		t.Fatalf("%+v", got)
	}
}
