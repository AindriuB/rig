package git

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWorktreesLockedAndPrunable(t *testing.T) {
	gitIdentity(t)
	repo, _ := newRepo(t)
	r := Repo{Dir: repo}
	base := t.TempDir()
	for _, n := range []string{"a", "b", "c"} {
		sh(t, repo, "worktree", "add", "-q", "-b", "task/"+n, filepath.Join(base, n))
	}
	sh(t, repo, "worktree", "lock", "--reason", "on a stick", filepath.Join(base, "a"))
	sh(t, repo, "worktree", "lock", filepath.Join(base, "b"))
	if err := os.RemoveAll(filepath.Join(base, "c")); err != nil {
		t.Fatal(err)
	}
	wts, err := r.Worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Worktree{}
	for _, w := range wts {
		got[filepath.Base(w.Path)] = w
	}
	if a := got["a"]; !a.Locked || a.LockedReason != "on a stick" {
		t.Errorf("a = %+v", a)
	}
	if b := got["b"]; !b.Locked || b.LockedReason != "" {
		t.Errorf("b = %+v", b)
	}
	if c := got["c"]; !c.Prunable || c.PrunableReason == "" || c.Locked {
		t.Errorf("c = %+v", c)
	}
	if err := r.WorktreePrune(ctx); err != nil {
		t.Fatal(err)
	}
	wts, _ = r.Worktrees(ctx)
	for _, w := range wts {
		if w.Prunable {
			t.Errorf("still prunable after prune: %+v", w)
		}
	}
}

func TestDeleteBranchAt(t *testing.T) {
	gitIdentity(t)
	repo, _ := newRepo(t)
	r := Repo{Dir: repo}
	sh(t, repo, "branch", "x")
	old := sh(t, repo, "rev-parse", "x")
	sh(t, repo, "checkout", "-q", "x")
	sh(t, repo, "commit", "-q", "--allow-empty", "-m", "more")
	sh(t, repo, "checkout", "-q", "main")
	if err := r.DeleteBranchAt(ctx, "x", old); !errors.Is(err, ErrRefMoved) {
		t.Fatalf("moved branch: err = %v", err)
	}
	tip := sh(t, repo, "rev-parse", "x")
	if err := r.DeleteBranchAt(ctx, "x", tip); err != nil {
		t.Fatal(err)
	}
	if ok, _ := r.BranchExists(ctx, "x"); ok {
		t.Fatal("branch survived")
	}
}

func TestDirtyCountAllIgnoresShowUntrackedConfig(t *testing.T) {
	repo, _ := newRepo(t)
	r := Repo{Dir: repo}
	sh(t, repo, "config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(repo, "u.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, _ := r.DirtyCount(ctx); n != 0 {
		t.Fatalf("DirtyCount = %d, premise broken", n)
	}
	if n, err := r.DirtyCountAll(ctx); err != nil || n != 1 {
		t.Fatalf("DirtyCountAll = %d, %v", n, err)
	}
}

func TestIgnoredPathsAndCheckIgnored(t *testing.T) {
	repo, _ := newRepo(t)
	r := Repo{Dir: repo}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("out/\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(repo, "out"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "out", "f"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "a.log"), []byte("x"), 0o644)
	got, err := r.IgnoredPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	has := map[string]bool{}
	for _, p := range got {
		has[p] = true
	}
	if !has["out/"] || !has["a.log"] || len(got) != 2 {
		t.Fatalf("IgnoredPaths = %v", got)
	}
	if ok, err := r.CheckIgnored(ctx, "a.log"); err != nil || !ok {
		t.Fatalf("CheckIgnored(a.log) = %v, %v", ok, err)
	}
	if ok, err := r.CheckIgnored(ctx, "b.txt"); err != nil || ok {
		t.Fatalf("CheckIgnored(b.txt) = %v, %v", ok, err)
	}
}

func TestIgnoredPathsUnquotedNonASCII(t *testing.T) {
	repo, _ := newRepo(t)
	r := Repo{Dir: repo}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("café/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(repo, "café"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "café", "f"), []byte("x"), 0o644)
	got, err := r.IgnoredPaths(ctx)
	if err != nil || len(got) != 1 || got[0] != "café/" {
		t.Fatalf("IgnoredPaths = %v, %v", got, err)
	}
}

func TestCheckIgnoredErrorIsNotNotIgnored(t *testing.T) {
	if ok, err := (Repo{Dir: t.TempDir()}).CheckIgnored(ctx, "a.log"); err == nil || ok {
		t.Fatalf("CheckIgnored outside a repository = %v, %v", ok, err)
	}
}

func TestOperationPerWorktree(t *testing.T) {
	gitIdentity(t)
	repo, _ := newRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	sh(t, repo, "worktree", "add", "-q", "-b", "task/w", wt)
	w := Repo{Dir: wt}
	if op, err := w.Operation(ctx); err != nil || op != "" {
		t.Fatalf("clean: %q, %v", op, err)
	}
	gd, err := w.AbsGitDir(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(gd, "rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	if op, err := w.Operation(ctx); err != nil || op != "rebase" {
		t.Fatalf("mid-rebase: %q, %v", op, err)
	}
	if op, _ := (Repo{Dir: repo}).Operation(ctx); op != "" {
		t.Fatalf("main checkout reports %q", op)
	}
}

func TestFetchPruneAndUnlandedCount(t *testing.T) {
	gitIdentity(t)
	repo, remote := newRepo(t)
	r := Repo{Dir: repo}
	sh(t, repo, "push", "-q", "origin", "main:gone")
	if err := r.FetchPrune(ctx, "origin"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := r.ResolveRef(ctx, "refs/remotes/origin/gone"); !ok {
		t.Fatal("premise: tracking ref missing")
	}
	sh(t, remote, "update-ref", "-d", "refs/heads/gone")
	if err := r.FetchPrune(ctx, "origin"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := r.ResolveRef(ctx, "refs/remotes/origin/gone"); ok {
		t.Fatal("tracking ref not pruned")
	}
	if err := r.FetchPrune(ctx, "nowhere"); err == nil {
		t.Fatal("fetch from a missing remote succeeded")
	}

	sh(t, repo, "checkout", "-q", "-b", "side")
	sh(t, repo, "commit", "-q", "--allow-empty", "-m", "one")
	sh(t, repo, "commit", "-q", "--allow-empty", "-m", "two")
	if n, err := r.UnlandedCount(ctx, "side", "main"); err != nil || n != 2 {
		t.Fatalf("UnlandedCount = %d, %v", n, err)
	}
	if n, err := r.UnlandedCount(ctx, "main", "side"); err != nil || n != 0 {
		t.Fatalf("UnlandedCount reversed = %d, %v", n, err)
	}
}
