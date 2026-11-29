package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initApp(t *testing.T, cwd string) (*app, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errOut bytes.Buffer
	return &app{stdout: &out, stderr: &errOut, cwd: cwd, getenv: func(string) string { return "" }}, &out, &errOut
}

func TestInitWritesEachTemplate(t *testing.T) {
	for _, tmpl := range []string{"minimal", "pr-gated", "kit-loop"} {
		t.Run(tmpl, func(t *testing.T) {
			repo, _ := newRepo(t)
			a, out, errOut := initApp(t, repo)
			if code := a.run(ctx, []string{"init", "--template", tmpl}); code != 0 {
				t.Fatalf("exit %d: %s", code, errOut)
			}
			file := filepath.Join(repo, ".rig", "workflow.json")
			if _, err := os.Stat(file); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "rig config set workflow "+file+" --global") {
				t.Errorf("next steps lack the config command with %s:\n%s", file, out)
			}
			v, _, verr := initApp(t, repo)
			if code := v.run(ctx, []string{"workflow", "validate", file}); code != 0 {
				t.Fatalf("validate exit %d: %s", code, verr)
			}
		})
	}
}

func TestInitRefusesThenForces(t *testing.T) {
	repo, _ := newRepo(t)
	file := filepath.Join(repo, ".rig", "workflow.json")
	a, _, _ := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal"}); code != 0 {
		t.Fatalf("first: %d", code)
	}
	first, _ := os.ReadFile(file)
	a, _, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "kit-loop"}); code != 1 {
		t.Fatalf("second: exit %d, want 1: %s", code, errOut)
	}
	if got, _ := os.ReadFile(file); !bytes.Equal(got, first) {
		t.Error("file changed on refusal")
	}
	a, _, _ = initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "kit-loop", "--force"}); code != 0 {
		t.Fatalf("force: %d", code)
	}
	if got, _ := os.ReadFile(file); bytes.Equal(got, first) {
		t.Error("--force did not rewrite")
	}
}

func TestInitOutCreatesParents(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "a", "b", "wf.json")
	a, stdout, errOut := initApp(t, dir)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", out, "--json"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Template, Path string
		Next           []string
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Template != "minimal" || got.Path != out || len(got.Next) != 3 {
		t.Errorf("json = %+v", got)
	}
}

func TestInitUnknownTemplate(t *testing.T) {
	for _, args := range [][]string{{"init"}, {"init", "--template", "nope"}} {
		a, _, errOut := initApp(t, t.TempDir())
		if code := a.run(ctx, args); code != 2 {
			t.Fatalf("%v: exit %d, want 2", args, code)
		}
		for _, n := range []string{"minimal", "pr-gated", "kit-loop"} {
			if !strings.Contains(errOut.String(), n) {
				t.Errorf("%v: stderr lacks %s: %s", args, n, errOut)
			}
		}
	}
}

func TestInitHelp(t *testing.T) {
	a, out, _ := initApp(t, t.TempDir())
	if code := a.run(ctx, []string{"init", "--help"}); code != 0 || !strings.Contains(out.String(), "rig init") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestInitIgnoresDotRig(t *testing.T) {
	repo, _ := newRepo(t)
	a, _, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	gi, _ := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if !strings.Contains(string(gi), "/.rig/") {
		t.Errorf(".gitignore lacks /.rig/: %q", gi)
	}
	st, err := exec.Command("git", "-C", repo, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(st), ".rig") {
		t.Errorf(".rig shows in git status:\n%s", st)
	}
}

func TestInitLeavesGitignoreWhenRigTracked(t *testing.T) {
	repo, _ := newRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, ".rig"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".rig", "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", ".rig/keep"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "track"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.RemoveAll(filepath.Join(repo, ".rig")); err != nil {
		t.Fatal(err)
	}
	a, _, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if gi, err := os.ReadFile(filepath.Join(repo, ".gitignore")); err == nil && strings.Contains(string(gi), ".rig") {
		t.Errorf(".gitignore changed: %q", gi)
	}
}
