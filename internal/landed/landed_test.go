package landed

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/forge/forgetest"
	"github.com/AindriuB/rig/internal/git"
)

var ctx = context.Background()

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// fixture is a clone whose origin/main has a squash commit, with a task
// branch tip that is not an ancestor of it.
type fixture struct {
	repo   git.Repo
	tip    string
	merged string // a commit already on origin/main
}

func setup(t *testing.T) fixture {
	t.Helper()
	origin := t.TempDir()
	run(t, origin, "init", "-q", "-b", "main")
	run(t, origin, "commit", "-q", "--allow-empty", "-m", "base")
	dir := t.TempDir()
	run(t, dir, "clone", "-q", origin, ".")
	run(t, dir, "checkout", "-q", "-b", "task/x")
	run(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
	tip := run(t, dir, "rev-parse", "HEAD")
	run(t, origin, "commit", "-q", "--allow-empty", "-m", "squash of work")
	run(t, dir, "fetch", "-q", "origin")
	return fixture{repo: git.Repo{Dir: dir}, tip: tip, merged: run(t, dir, "rev-parse", "origin/main")}
}

func input(f fixture, fg forge.Forge) Input {
	return Input{DefaultBranch: "main", Branch: "task/x", Tip: f.tip, Forge: fg}
}

func mergedPR(f fixture) forge.PullRequest {
	return forge.PullRequest{Number: 7, State: forge.StateMerged, Head: "task/x", HeadSHA: f.tip, Base: "main"}
}

func TestAncestorProof(t *testing.T) {
	f := setup(t)
	in := input(f, nil)
	in.Tip = f.merged
	got, err := Check(ctx, f.repo, in)
	if err != nil || !got.Landed || got.Proof != ProofAncestor {
		t.Fatalf("got %+v, %v; want landed by ancestor", got, err)
	}
}

func TestNoOriginRefIsNotProven(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	run(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	tip := run(t, dir, "rev-parse", "HEAD")
	in := Input{DefaultBranch: "main", Branch: "task/x", Tip: tip}
	got, err := Check(ctx, git.Repo{Dir: dir}, in)
	if err != nil || got.Landed {
		t.Fatalf("got %+v, %v; want not landed, no error", got, err)
	}
}

func TestOfflineSquashNotLanded(t *testing.T) {
	f := setup(t)
	got, err := Check(ctx, f.repo, input(f, nil))
	if err != nil || got.Landed {
		t.Fatalf("got %+v, %v; want not landed", got, err)
	}
}

func TestForgeProof(t *testing.T) {
	f := setup(t)
	t.Run("recorded PR first", func(t *testing.T) {
		fg := &forgetest.Forge{PRs: []forge.PullRequest{mergedPR(f)}}
		in := input(f, fg)
		in.PR = 7
		got, err := Check(ctx, f.repo, in)
		if err != nil || got.Proof != ProofForge {
			t.Fatalf("got %+v, %v; want forge", got, err)
		}
		if len(fg.Calls) != 1 || !strings.HasPrefix(fg.Calls[0], "ViewPR 7") {
			t.Errorf("calls = %v; want ViewPR 7 only", fg.Calls)
		}
	})
	t.Run("by head branch", func(t *testing.T) {
		fg := &forgetest.Forge{PRs: []forge.PullRequest{mergedPR(f)}}
		got, err := Check(ctx, f.repo, input(f, fg))
		if err != nil || got.Proof != ProofForge {
			t.Fatalf("got %+v, %v; want forge", got, err)
		}
	})
}

func TestForgeFallsBackToHeadSearch(t *testing.T) {
	f := setup(t)
	other := mergedPR(f)
	other.Number = 8
	stale := mergedPR(f)
	stale.State = forge.StateClosed
	cases := map[string][]forge.PullRequest{
		"recorded PR does not prove": {stale, other},
		"recorded PR not found":      {other},
	}
	for name, prs := range cases {
		t.Run(name, func(t *testing.T) {
			in := input(f, &forgetest.Forge{PRs: prs})
			in.PR = 7
			got, err := Check(ctx, f.repo, in)
			if err != nil || got.Proof != ProofForge {
				t.Fatalf("got %+v, %v; want forge", got, err)
			}
		})
	}
}

func TestForgeDoesNotProve(t *testing.T) {
	f := setup(t)
	cases := map[string]func(*forge.PullRequest){
		"other head sha": func(p *forge.PullRequest) { p.HeadSHA = "deadbeef" },
		"other base":     func(p *forge.PullRequest) { p.Base = "release" },
		"not merged":     func(p *forge.PullRequest) { p.State = forge.StateClosed },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			pr := mergedPR(f)
			mutate(&pr)
			in := input(f, &forgetest.Forge{PRs: []forge.PullRequest{pr}})
			in.PR = 7
			got, err := Check(ctx, f.repo, in)
			if err != nil || got.Landed {
				t.Fatalf("got %+v, %v; want not landed", got, err)
			}
		})
	}
}

// viewFails fails only ViewPR; ListPRs would still prove the landing.
type viewFails struct {
	*forgetest.Forge
	err error
}

func (v viewFails) ViewPR(context.Context, string) (forge.PullRequest, error) {
	return forge.PullRequest{}, v.err
}

func TestErrors(t *testing.T) {
	f := setup(t)
	t.Run("empty default branch", func(t *testing.T) {
		in := input(f, nil)
		in.DefaultBranch = ""
		if _, err := Check(ctx, f.repo, in); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("forge error", func(t *testing.T) {
		boom := errors.New("boom")
		got, err := Check(ctx, f.repo, input(f, &forgetest.Forge{Err: boom}))
		if !errors.Is(err, boom) || got.Landed {
			t.Fatalf("got %+v, %v; want the forge error", got, err)
		}
	})
	t.Run("recorded PR lookup error", func(t *testing.T) {
		boom := errors.New("boom")
		in := input(f, viewFails{&forgetest.Forge{PRs: []forge.PullRequest{mergedPR(f)}}, boom})
		in.PR = 7
		got, err := Check(ctx, f.repo, in)
		if !errors.Is(err, boom) || got.Landed {
			t.Fatalf("got %+v, %v; want the forge error", got, err)
		}
	})
}

func TestUnknownTipFallsThroughToForge(t *testing.T) {
	f := setup(t)
	for _, tip := range []string{"", "1111111111111111111111111111111111111111"} {
		in := input(f, nil)
		in.Tip = tip
		if got, err := Check(ctx, f.repo, in); err != nil || got.Landed {
			t.Fatalf("tip %q no forge: got %+v, %v; want not landed", tip, got, err)
		}
	}
	pr := mergedPR(f)
	pr.HeadSHA = "1111111111111111111111111111111111111111"
	in := input(f, &forgetest.Forge{PRs: []forge.PullRequest{pr}})
	in.Tip = pr.HeadSHA
	got, err := Check(ctx, f.repo, in)
	if err != nil || got.Proof != ProofForge {
		t.Fatalf("got %+v, %v; want forge", got, err)
	}
}
