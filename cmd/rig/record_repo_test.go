package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/git"
)

// records returns the common dirs recorded under home, one per file.
func records(t *testing.T, home string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(home, ".rig", "repos", "*"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var v struct{ CommonDir string }
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out = append(out, v.CommonDir)
	}
	return out
}

func commonDir(t *testing.T, repo string) string {
	t.Helper()
	dir, err := git.Repo{Dir: repo}.CommonDir(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// rigHome runs a command in repo with the given home, and fails unless it works.
func rigHome(t *testing.T, repo, home string, args ...string) {
	t.Helper()
	if r := rig(t, repo, nil, map[string]string{"HOME": home, "USERPROFILE": home}, args...); r.code != 0 {
		t.Fatalf("%v: %+v", args, r)
	}
}

func TestRecordRepoFirstWrite(t *testing.T) {
	for name, write := range map[string][]string{
		"task": {"task", "new", "--slug", "x", "--title", "X"},
		"note": {"note", "add", "--kind", "history", "--text", "x"},
	} {
		repo, _ := newRepo(t)
		home := t.TempDir()
		rigHome(t, repo, home, write...)
		if got := records(t, home); len(got) != 1 || got[0] != commonDir(t, repo) {
			t.Fatalf("%s: records %q, want %q", name, got, commonDir(t, repo))
		}
		reader := t.TempDir()
		rigHome(t, repo, reader, "next")
		rigHome(t, repo, reader, "events")
		rigHome(t, repo, reader, "task", "list")
		if got := records(t, reader); got != nil {
			t.Fatalf("%s: reads recorded %q", name, got)
		}
	}
}

func TestRecordRepoWorktreeAndClone(t *testing.T) {
	repo, _ := newRepo(t)
	home := t.TempDir()
	note := []string{"note", "add", "--kind", "history", "--text", "x"}
	rigHome(t, repo, home, note...)
	linked := filepath.Join(filepath.Dir(repo), "linked")
	gitc(t, repo, "worktree", "add", "-q", "-b", "side", linked)
	rigHome(t, linked, home, note...)
	// Not every system lets a test make a symlink.
	link := filepath.Join(filepath.Dir(repo), "link")
	if err := os.Symlink(linked, link); err == nil {
		rigHome(t, link, home, note...)
	} else {
		t.Log(err)
	}
	if got := records(t, home); len(got) != 1 {
		t.Fatalf("one repository has records %q", got)
	}
	clone := filepath.Join(filepath.Dir(repo), "clone")
	gitc(t, repo, "clone", "-q", repo, clone)
	rigHome(t, clone, home, note...)
	if got := records(t, home); len(got) != 2 {
		t.Fatalf("after a clone, records %q, want 2", got)
	}
}

var varying = regexp.MustCompile(`\b[tn]-[0-9a-z]{4}\b|[0-9A-HJKMNP-TV-Z]{26}|\d{4}-\d\d-\d\dT[0-9:.]+Z`)

func TestRecordRepoNoHome(t *testing.T) {
	write := func(t *testing.T, home string) []result {
		t.Helper()
		repo, _ := newRepo(t)
		var all []result
		for _, args := range [][]string{
			{"task", "new", "--slug", "x", "--title", "X"},
			{"note", "add", "--kind", "history", "--text", "x"},
		} {
			var out, errOut bytes.Buffer
			// RIG_WORKFLOW: without it rig reads the global config and stops with no home.
			env := map[string]string{"HOME": home, "USERPROFILE": home, "RIG_WORKFLOW": "basic"}
			a := &app{stdout: &out, stderr: &errOut, cwd: repo, getenv: func(k string) string { return env[k] }}
			a.store = a.openStore
			code := a.run(ctx, args)
			all = append(all, result{code, varying.ReplaceAllString(out.String(), "_"), varying.ReplaceAllString(errOut.String(), "_")})
		}
		// An unknown home must not become a path under the current folder.
		for _, dir := range []string{repo, "."} {
			if _, err := os.Lstat(filepath.Join(dir, ".rig", "repos")); err == nil {
				t.Fatalf("%s/.rig/repos was made", dir)
			}
		}
		return all
	}

	want := write(t, t.TempDir())
	for _, r := range want {
		if r.code != 0 || strings.TrimSpace(r.out) == "" {
			t.Fatalf("with a good home: %+v", r)
		}
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	readOnly := t.TempDir()
	if err := os.Chmod(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnly, 0o700) })
	// The process has no home either, or homeDir would fall back to it.
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	for name, home := range map[string]string{"no home": "", "a home that is a file": file, "a read-only home": readOnly} {
		for i, r := range write(t, home) {
			if r != want[i] {
				t.Errorf("%s: %+v, want %+v", name, r, want[i])
			}
		}
	}
}
