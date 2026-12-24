package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func initApp(t *testing.T, cwd string) (*app, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errOut bytes.Buffer
	// A home of its own: init reads the global config there.
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "HOME" || k == "USERPROFILE" {
			return home
		}
		return ""
	}
	return &app{stdout: &out, stderr: &errOut, cwd: cwd, getenv: getenv}, &out, &errOut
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
			enc, _ := json.Marshal(file)
			if !strings.Contains(out.String(), `"workflow": `+string(enc)) || !strings.Contains(out.String(), "~/.rig/config.json") {
				t.Errorf("next steps lack the config.json instruction with %s:\n%s", file, out)
			}
			if strings.Contains(out.String(), "rig config set workflow") {
				t.Errorf("next steps still mention rig config set workflow:\n%s", out)
			}
			if !strings.Contains(out.String(), "rig workflow show") {
				t.Errorf("next steps lack rig workflow show:\n%s", out)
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
	st := gitc(t, repo, "status", "--porcelain", "--untracked-files=all")
	if strings.Contains(string(st), ".rig") {
		t.Errorf(".rig shows in git status:\n%s", st)
	}
}

func TestInitRefusesSymlinkedGitignore(t *testing.T) {
	repo, _ := newRepo(t)
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("orig\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(repo, ".gitignore")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	a, _, _ := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal"}); code == 0 {
		t.Fatal("init succeeded through a symlinked .gitignore")
	}
	if got, _ := os.ReadFile(target); string(got) != "orig\n" {
		t.Errorf("target modified: %q", got)
	}
}

func TestInitRefusesSymlinkedRigDir(t *testing.T) {
	repo, _ := newRepo(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, ".rig")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	a, _, _ := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal"}); code == 0 {
		t.Fatal("init succeeded through a symlinked .rig")
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("files written outside the repo: %v", ents)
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
	gitc(t, repo, "add", ".rig/keep")
	gitc(t, repo, "commit", "-qm", "track")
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

// linkedWorkflow makes <repo>/.rig/workflow.json a symlink to target.
func linkedWorkflow(t *testing.T, repo, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(repo, ".rig"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(repo, ".rig", "workflow.json")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
}

func TestInitRefusesDanglingWorkflowLink(t *testing.T) {
	for _, args := range [][]string{
		{"init", "--template", "minimal"},
		{"init", "--template", "minimal", "--out", ".rig/workflow.json"},
	} {
		repo, _ := newRepo(t)
		target := filepath.Join(t.TempDir(), "missing")
		linkedWorkflow(t, repo, target)
		a, _, _ := initApp(t, repo)
		if code := a.run(ctx, args); code == 0 {
			t.Fatalf("%v succeeded through a dangling link", args)
		}
		if _, err := os.Lstat(target); err == nil {
			t.Errorf("%v created %s outside the repo", args, target)
		}
	}
}

func TestInitRefusesLinkToOutsideFileEvenForced(t *testing.T) {
	for _, args := range [][]string{
		{"init", "--template", "minimal", "--force"},
		{"init", "--template", "minimal", "--force", "--out", ".rig/workflow.json"},
	} {
		repo, _ := newRepo(t)
		target := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(target, []byte("orig\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		linkedWorkflow(t, repo, target)
		a, _, _ := initApp(t, repo)
		if code := a.run(ctx, args); code == 0 {
			t.Fatalf("%v succeeded through a link", args)
		}
		if got, _ := os.ReadFile(target); string(got) != "orig\n" {
			t.Errorf("%v modified the target: %q", args, got)
		}
	}
}

func TestInitOutUnderRigIgnoresDotRig(t *testing.T) {
	repo, _ := newRepo(t)
	a, _, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", ".rig/workflow.json"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	gi, _ := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if !strings.Contains(string(gi), "/.rig/") {
		t.Errorf(".gitignore lacks /.rig/: %q", gi)
	}
}

func TestInitOutRefusesSymlinkedRigDir(t *testing.T) {
	repo, _ := newRepo(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, ".rig")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	a, _, _ := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", ".rig/workflow.json"}); code == 0 {
		t.Fatal("init --out succeeded through a symlinked .rig")
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("files written outside the repo: %v", ents)
	}
}

// viaLink returns repo's path spelled through a symlinked parent directory.
func viaLink(t *testing.T, repo string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "lnk")
	if err := os.Symlink(filepath.Dir(repo), link); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	return filepath.Join(link, filepath.Base(repo))
}

// caseInsensitive reports whether repo's disk folds case.
func caseInsensitive(t *testing.T, repo string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(repo, ".GIT"))
	return err == nil
}

func TestInitOutAbsoluteViaSymlinkedParentIgnoresDotRig(t *testing.T) {
	repo, _ := newRepo(t)
	out := filepath.Join(viaLink(t, repo), ".rig", "workflow.json")
	a, _, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", out}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	gi, _ := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if !strings.Contains(string(gi), "/.rig/") {
		t.Errorf(".gitignore lacks /.rig/: %q", gi)
	}
}

func TestInitOutAbsoluteViaSymlinkedParentRefusesSymlinkedRigDir(t *testing.T) {
	repo, _ := newRepo(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, ".rig")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	out := filepath.Join(viaLink(t, repo), ".rig", "workflow.json")
	a, _, _ := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", out}); code == 0 {
		t.Fatal("init --out succeeded through a symlinked .rig")
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("files written outside the repo: %v", ents)
	}
}

func TestInitOutUpperCaseRigIgnoresDotRig(t *testing.T) {
	repo, _ := newRepo(t)
	if !caseInsensitive(t, repo) {
		t.Skip("case-sensitive filesystem")
	}
	a, _, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", ".RIG/workflow.json"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	gi, _ := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if !strings.Contains(string(gi), "/.rig/") {
		t.Errorf(".gitignore lacks /.rig/: %q", gi)
	}
}

func TestInitOutUpperCaseRigRefusesSymlinkedRigDir(t *testing.T) {
	repo, _ := newRepo(t)
	if !caseInsensitive(t, repo) {
		t.Skip("case-sensitive filesystem")
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, ".rig")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	a, _, _ := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", ".RIG/workflow.json"}); code == 0 {
		t.Fatal("init --out succeeded through a symlinked .rig")
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("files written outside the repo: %v", ents)
	}
}

func TestInitNextStepsPerRepoForm(t *testing.T) {
	repo, _ := newRepo(t)
	gitc(t, repo, "remote", "set-url", "origin", "git@Example.com:org/proj.git")
	a, out, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	enc, _ := json.Marshal(filepath.Join(repo, ".rig", "workflow.json"))
	want := `add "repos": {"example.com/org/proj": {"workflow": ` + string(enc) + `}} to ~/.rig/config.json by hand, merging the entry into any existing "repos" object instead of adding a second "repos" key`
	if !strings.Contains(out.String(), want) {
		t.Errorf("missing %s:\n%s", want, out)
	}
	if strings.Contains(out.String(), "all repositories") {
		t.Errorf("per-repo form must not carry the all-repos warning:\n%s", out)
	}
}

func TestInitNextStepsFallbackWithoutOrigin(t *testing.T) {
	repo, _ := newRepo(t)
	gitc(t, repo, "remote", "remove", "origin")
	a, out, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	enc, _ := json.Marshal(filepath.Join(repo, ".rig", "workflow.json"))
	if !strings.Contains(out.String(), `add "workflow": `+string(enc)+` to ~/.rig/config.json`) ||
		!strings.Contains(out.String(), "applies to all repositories") || strings.Contains(out.String(), `"repos"`) {
		t.Errorf("bad fallback:\n%s", out)
	}
}

func TestInitNextStepsEscapePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a double quote is not valid in a Windows file name")
	}
	repo, _ := newRepo(t)
	dir := filepath.Join(repo, `we"ird`)
	a, out, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", filepath.Join(dir, "w.json"), "--json"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	enc, _ := json.Marshal(filepath.Join(dir, "w.json"))
	if string(enc) == `"`+filepath.Join(dir, "w.json")+`"` {
		t.Fatal("test path needs escaping")
	}
	var got struct{ Next []string }
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Next[0], `"workflow": `+string(enc)) {
		t.Errorf("path not JSON-encoded: %s", got.Next[0])
	}
}

func TestInitOutDotRigItselfRefused(t *testing.T) {
	repo, _ := newRepo(t)
	a, _, errOut := initApp(t, repo)
	if code := a.run(ctx, []string{"init", "--template", "minimal", "--out", ".rig"}); code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, errOut)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".rig")); err == nil {
		t.Error(".rig was created")
	}
}

// initHints runs init as text and then as JSON, with global as the config file
// unless it is "", and wants the hint that hint makes of the workflow's path.
func initHints(t *testing.T, repo, global string, hint func(path string) string) (home string) {
	t.Helper()
	enc, err := json.Marshal(filepath.Join(repo, ".rig", "workflow.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := hint(string(enc))
	a, out, errOut := initApp(t, repo)
	home = a.getenv("HOME")
	if global != "" {
		writeGlobalConfig(t, home, global)
	}
	if code := a.run(ctx, []string{"init", "--template", "minimal"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out.String(), "Next steps:\n  "+want+"\n") {
		t.Errorf("want the hint %s:\n%s", want, out)
	}
	j, jout, jerr := initApp(t, repo)
	j.getenv = a.getenv
	if code := j.run(ctx, []string{"init", "--template", "minimal", "--force", "--json"}); code != 0 {
		t.Fatalf("--json: exit %d: %s", code, jerr)
	}
	var got struct{ Next []string }
	if err := json.Unmarshal(jout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Next) == 0 || got.Next[0] != want {
		t.Errorf("next = %q, want first %q", got.Next, want)
	}
	return home
}

// hintRepo is a repository whose origin has the key github.com/Acme/rig.
func hintRepo(t *testing.T) string {
	t.Helper()
	isolate(t)
	repo, _ := newRepo(t)
	gitc(t, repo, "remote", "set-url", "origin", "git@github.com:Acme/rig.git")
	return repo
}

func inSection(name string) func(string) string {
	return func(path string) string {
		return `set "workflow": ` + path + ` by hand in the section "` + name + `" that "repos" in ~/.rig/config.json already has`
	}
}

func TestFollowUp155InitNamesSectionInOtherCase(t *testing.T) {
	repo := hintRepo(t)
	const rest = `"push.prefixes": ["only"]`
	home := initHints(t, repo, `{"repos": {"github.com/acme/rig": {`+rest+`}}}`, inSection("github.com/acme/rig"))

	workflow := filepath.Join(repo, ".rig", "workflow.json")
	enc, _ := json.Marshal(workflow)
	writeGlobalConfig(t, home, `{"repos": {"github.com/acme/rig": {"workflow": `+string(enc)+`, `+rest+`}}}`)
	env := map[string]string{"HOME": home, "USERPROFILE": home}
	for key, want := range map[string]string{"workflow": workflow, "push.prefixes": "only"} {
		r := rig(t, repo, nil, env, "config", "get", key)
		if r.code != 0 || !strings.Contains(r.out, want) || strings.Contains(r.out, "record") {
			t.Errorf("config get %s: %+v", key, r)
		}
	}
}

func TestFollowUp155InitNamesExactSection(t *testing.T) {
	for name, global := range map[string]string{
		"alone":          `{"repos": {"github.com/Acme/rig": {}}}`,
		"beside another": `{"repos": {"github.com/ACME/rig": {}, "github.com/Acme/rig": {}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			initHints(t, hintRepo(t), global, inSection("github.com/Acme/rig"))
		})
	}
}

func TestFollowUp155InitKeepsHint(t *testing.T) {
	added := func(path string) string {
		return `add "repos": {"github.com/Acme/rig": {"workflow": ` + path + `}} to ~/.rig/config.json by hand, merging the entry into any existing "repos" object instead of adding a second "repos" key`
	}
	for name, global := range map[string]string{
		"no file":       "",
		"other section": `{"repos": {"github.com/acme/other": {}}}`,
		"not JSON":      `{"repos": {"github.com/Acme/rig": {}}`,
		"bad key":       `{"repos": {"github.com/Acme/rig": {"no.such.key": 1}}}`,
	} {
		t.Run(name, func(t *testing.T) { initHints(t, hintRepo(t), global, added) })
	}
	t.Run("no origin", func(t *testing.T) {
		repo := hintRepo(t)
		gitc(t, repo, "remote", "remove", "origin")
		initHints(t, repo, `{"repos": {"github.com/Acme/rig": {}}}`, func(path string) string {
			return `add "workflow": ` + path + ` to ~/.rig/config.json by hand; it applies to all repositories`
		})
	})
}
