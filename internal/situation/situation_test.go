package situation

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

func TestBuildWorktree(t *testing.T) {
	dir, second, plain := t.TempDir(), t.TempDir(), t.TempDir()
	// A checkout has a .git folder (main) or a .git file (linked worktree).
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second, ".git"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "gone")
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		branch string
		wts    []Worktree
		want   string
	}{
		"match":                   {"b", []Worktree{{Path: second, Branch: "other"}, {Path: dir, Branch: "b"}}, dir},
		"first of two":            {"b", []Worktree{{Path: dir, Branch: "b"}, {Path: second, Branch: "b"}}, dir},
		"missing folder skipped":  {"b", []Worktree{{Path: gone, Branch: "b"}, {Path: second, Branch: "b"}}, second},
		"no .git entry skipped":   {"b", []Worktree{{Path: plain, Branch: "b"}, {Path: second, Branch: "b"}}, second},
		"a file is no folder":     {"b", []Worktree{{Path: file, Branch: "b"}}, ""},
		"separators":              {"b", []Worktree{{Path: filepath.ToSlash(dir), Branch: "b"}}, dir},
		"detached without branch": {"", []Worktree{{Path: dir}}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d, err := Build(context.Background(), Input{
				Task: store.Task{Branch: c.branch}, WF: &workflow.Workflow{}, Worktrees: c.wts,
			})
			if err != nil {
				t.Fatal(err)
			}
			if d.Head.Worktree != c.want {
				t.Errorf("worktree = %q, want %q", d.Head.Worktree, c.want)
			}
		})
	}
}

func TestBuildRecordEvidence(t *testing.T) {
	const sha = "0123456789012345678901234567890123456789"
	d, err := Build(context.Background(), Input{
		Head: sha,
		Task: store.Task{Evals: []store.Eval{{Stage: "test", Verdict: "pass", Sha: sha,
			Spec: "A", Run: "r-1", Evidence: []string{"log:a"}}}},
		WF: &workflow.Workflow{Evals: map[string]workflow.Stage{"test": {Pass: []string{"pass"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := d.Evals[0].Record
	if r == nil || r.Spec != "A" || r.Run != "r-1" || !reflect.DeepEqual(r.Evidence, []string{"log:a"}) {
		t.Errorf("record = %+v", r)
	}
}
