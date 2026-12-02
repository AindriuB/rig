package clean

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/forge/forgetest"
	"github.com/AindriuB/rig/internal/git"
)

var bg = context.Background()

// fx is a repository with an origin, a main checkout and task worktrees.
type fx struct {
	t      *testing.T
	main   string
	remote string
	wtRoot string
	forge  *forgetest.Forge
	tasks  []Task
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newFx(t *testing.T) *fx {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fx{t: t, remote: filepath.Join(root, "origin.git"), main: filepath.Join(root, "repo"),
		wtRoot: filepath.Join(root, "wts"), forge: &forgetest.Forge{}}
	sh(t, root, "init", "-q", "--bare", "-b", "main", f.remote)
	sh(t, root, "init", "-q", "-b", "main", f.main)
	sh(t, f.main, "commit", "-q", "--allow-empty", "-m", "first")
	sh(t, f.main, "remote", "add", "origin", f.remote)
	sh(t, f.main, "push", "-q", "origin", "main")
	return f
}

// task adds a task whose branch task/<slug> has a worktree at <wtRoot>/<slug>.
func (f *fx) task(slug, state string) string {
	f.t.Helper()
	dir := filepath.Join(f.wtRoot, slug)
	sh(f.t, f.main, "worktree", "add", "-q", "-b", "task/"+slug, dir, "main")
	f.tasks = append(f.tasks, Task{Slug: slug, Branch: "task/" + slug, State: state})
	return dir
}

// branchOnly adds a task branch with no worktree.
func (f *fx) branchOnly(slug, state string) {
	sh(f.t, f.main, "branch", "task/"+slug, "main")
	f.tasks = append(f.tasks, Task{Slug: slug, Branch: "task/" + slug, State: state})
}

func (f *fx) setMerged(slug, sha string) {
	for i := range f.tasks {
		if f.tasks[i].Slug == slug {
			f.tasks[i].MergedSHA = sha
		}
	}
}

func (f *fx) commit(dir, file string) string {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0o644); err != nil {
		f.t.Fatal(err)
	}
	sh(f.t, dir, "add", file)
	sh(f.t, dir, "commit", "-q", "-m", "add "+file)
	return sh(f.t, dir, "rev-parse", "HEAD")
}

// land fast-forwards main to the branch and pushes it, so origin/main has it.
func (f *fx) land(branch string) {
	sh(f.t, f.main, "merge", "-q", "--ff-only", branch)
	sh(f.t, f.main, "push", "-q", "origin", "main")
}

func (f *fx) write(path, content string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func noLsof(context.Context) ([]byte, error) { return nil, nil }

func (f *fx) input(o Options) Input {
	return Input{
		Repo: git.Repo{Dir: f.main}, Current: f.main, Default: "main", Tasks: f.tasks,
		IsMerged:  func(s string) bool { return s == "merged" },
		IsDropped: func(s string) bool { return s == "dropped" },
		Forge:     f.forge, Opts: o, Lsof: noLsof,
	}
}

func (f *fx) run(o Options) *Report {
	f.t.Helper()
	r, err := Run(bg, f.input(o))
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fx) branchTip(branch string) string {
	tip, ok, err := git.Repo{Dir: f.main}.ResolveRef(bg, "refs/heads/"+branch)
	if err != nil {
		f.t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return tip
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// find returns the item of a kind whose path or branch equals key.
func find(t *testing.T, r *Report, kind, key string) Item {
	t.Helper()
	for _, it := range r.Items {
		if it.Kind == kind && (it.Path == key || it.Branch == key || strings.HasSuffix(it.Path, "/"+key)) {
			return it
		}
	}
	t.Fatalf("no %s item for %q in %+v", kind, key, r.Items)
	return Item{}
}

func wantItem(t *testing.T, r *Report, kind, key, action, reason string) Item {
	t.Helper()
	it := find(t, r, kind, key)
	if it.Action != action || it.Reason != reason {
		t.Fatalf("%s %s: action=%q reason=%q (%s), want %q %q", kind, key, it.Action, it.Reason, it.Message, action, reason)
	}
	return it
}
