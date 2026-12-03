package clean

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRecheckHeadDetachedInWorktree(t *testing.T) {
	f := newFx(t)
	dir := f.task("w", "merged")
	in := f.input(Options{Apply: true})
	in.Hook = func(it Item) {
		if it.Kind == KindWorktree {
			sh(t, it.Path, "checkout", "-q", "--detach")
			f.commit(it.Path, "late.go")
		}
	}
	rep, err := Run(bg, in)
	if err != nil {
		t.Fatal(err)
	}
	wantItem(t, rep, KindWorktree, "w", ActionKept, "moved")
	if !exists(dir) || f.branchTip("task/w") == "" {
		t.Fatal("worktree or branch removed")
	}
}

func TestRunErrorKeepsReport(t *testing.T) {
	f := newFx(t)
	a := f.task("a", "merged")
	b := f.task("b", "merged")
	f.commit(a, "a.go")
	f.land("task/a")
	f.commit(b, "b.go")
	f.forge.Err = errors.New("forge down")
	rep, err := Run(bg, f.input(Options{Apply: true, Online: true}))
	if err == nil || rep == nil {
		t.Fatalf("rep=%v err=%v", rep, err)
	}
	wantItem(t, rep, KindWorktree, "a", ActionRemoved, "")
	if exists(a) || !exists(b) {
		t.Fatal("unexpected removals")
	}
}

func TestRunLsofExitCodes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell-script lsof")
	}
	fake := func(t *testing.T, body string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "lsof"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	t.Run("exit 0 gives output", func(t *testing.T) {
		fake(t, "echo n/x\nexit 0\n")
		out, err := runLsof(bg)
		if err != nil || !strings.Contains(string(out), "n/x") {
			t.Fatalf("%q %v", out, err)
		}
	})
	t.Run("exit 1 empty means none open", func(t *testing.T) {
		fake(t, "exit 1\n")
		if out, err := runLsof(bg); err != nil || len(out) != 0 {
			t.Fatalf("%q %v", out, err)
		}
	})
	t.Run("exit 1 with output is an error", func(t *testing.T) {
		fake(t, "echo n/x\nexit 1\n")
		if _, err := runLsof(bg); err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("exit 2 is an error", func(t *testing.T) {
		fake(t, "exit 2\n")
		if _, err := runLsof(bg); err == nil {
			t.Fatal("want error")
		}
	})
}

func TestPruneSkippedWhenSetChangesAfterListing(t *testing.T) {
	f := newFx(t)
	dir := f.task("p", "merged")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	stranger := filepath.Join(f.wtRoot, "stranger")
	in := f.input(Options{Apply: true})
	in.Hook = func(it Item) {
		if it.Kind == KindPrunable {
			sh(t, f.main, "worktree", "add", "-q", "--detach", stranger, "main")
			if err := os.RemoveAll(stranger); err != nil {
				t.Fatal(err)
			}
		}
	}
	rep, err := Run(bg, in)
	if err != nil {
		t.Fatal(err)
	}
	wantItem(t, rep, KindPrunable, dir, ActionKept, "prune-blocked")
	if !strings.Contains(sh(t, f.main, "worktree", "list", "--porcelain"), "stranger") {
		t.Fatal("stranger entry was pruned")
	}
}

func TestBuildDirParentSwappedForSymlink(t *testing.T) {
	f := bd(t, "wt-184")
	in := f.input(Options{Apply: true, BuildDirs: patterns})
	in.Hook = func(it Item) {
		if it.Kind == KindBuildDir {
			dir := filepath.Join(f.main, "target")
			if err := os.Rename(dir, dir+".bak"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dir+".bak", dir); err != nil {
				t.Fatal(err)
			}
		}
	}
	rep, err := Run(bg, in)
	if err != nil {
		t.Fatal(err)
	}
	wantItem(t, rep, KindBuildDir, "target/wt-184", ActionKept, "symlink")
	if !exists(filepath.Join(f.main, "target.bak", "wt-184", "out.o")) {
		t.Fatal("folder content removed")
	}
}

func TestPathNormalisation(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "r", "main")
	slash := filepath.ToSlash(root)
	if normPath(slash) != root || normPath(root+"/") != root {
		t.Fatalf("normPath: %q %q", normPath(slash), normPath(root+"/"))
	}
	if normPath("") != "" {
		t.Fatal("empty path must stay empty")
	}
	if !within(slash+"/sub/x", root) || !within(root, slash) || within(slash+"x", root) {
		t.Fatal("within must agree across slash forms")
	}
	if (pathKey(strings.ToUpper(root)) == pathKey(root)) != (runtime.GOOS == "windows") {
		t.Fatal("pathKey case folding is for Windows only")
	}
}
