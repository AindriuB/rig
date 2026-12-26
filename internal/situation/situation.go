// Package situation gathers the facts a session judges a task from: state,
// head, evals, blocking findings, claim, budgets and pull request. It reports
// facts only and writes nothing.
package situation

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/AindriuB/rig/internal/claim"
	"github.com/AindriuB/rig/internal/head"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

// ForgeUnavailable is the error a PR reports when the forge was not asked or
// failed.
const ForgeUnavailable = "forge-unavailable"

// PRFacts is what the forge says about a pull request.
type PRFacts struct {
	State   string
	HeadSHA string
}

// Worktree is one entry of the repository's worktree list.
type Worktree struct {
	Path   string
	Branch string // "" when detached or bare
}

// Input is everything Build reads.
type Input struct {
	Task     store.Task
	WF       *workflow.Workflow
	Head     string // branch head, "" when the branch does not exist
	Findings []store.Finding
	Repo     head.Commits
	// Worktrees is git's list, in git's order.
	Worktrees []Worktree
	// Asker is the asking holder; nil when the caller gave no pid.
	Asker *claim.Holder
	// Machine is this machine's id, used to judge a claim without an Asker.
	Machine string
	Start   func(int) (uint64, bool, error)
	// PR asks the forge about the task's pull request; nil means offline.
	PR func(ctx context.Context, number int) (PRFacts, error)
}

// Doc is the situation document.
type Doc struct {
	Task       TaskID                  `json:"task"`
	State      StateDoc                `json:"state"`
	Head       HeadDoc                 `json:"head"`
	Shas       map[string]ShaDoc       `json:"shas"`
	Evals      []EvalDoc               `json:"evals"`
	Findings   FindingsDoc             `json:"findings"`
	Claim      *ClaimDoc               `json:"claim"`
	Budgets    []workflow.BudgetStatus `json:"budgets"`
	PR         *PRDoc                  `json:"pr"`
	PRComments *struct{}               `json:"prComments"`
}

// TaskID names the task.
type TaskID struct {
	ID    string `json:"id"`
	Short string `json:"short"`
	Slug  string `json:"slug"`
}

// StateDoc is the recorded and the effective state.
type StateDoc struct {
	Recorded  string `json:"recorded"`
	Effective string `json:"effective"`
}

// HeadDoc is the task's branch and its tip.
type HeadDoc struct {
	Branch string `json:"branch"`
	Sha    string `json:"sha"`
	// Worktree is the folder that has the branch checked out, or "".
	Worktree string `json:"worktree"`
}

// ShaDoc is one state's recorded sha judged against the head.
type ShaDoc struct {
	Sha         string `json:"sha"`
	AtHead      bool   `json:"atHead"`
	StaleReason string `json:"staleReason,omitempty"`
}

// RecordDoc is the eval record that decides a stage.
type RecordDoc struct {
	ID      string    `json:"id"`
	Verdict string    `json:"verdict"`
	Sha     string    `json:"sha"`
	Actor   string    `json:"actor"`
	Time    time.Time `json:"time"`
	// Spec, Run and Evidence are as the record holds them.
	Spec     string   `json:"spec,omitempty"`
	Run      string   `json:"run,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
}

// EvalDoc is one declared stage.
type EvalDoc struct {
	Stage      string     `json:"stage"`
	Status     string     `json:"status"`
	Record     *RecordDoc `json:"record"`
	Superseded int        `json:"superseded"`
	// StaleReason is why the record's commit is not the head, else absent.
	StaleReason string `json:"staleReason,omitempty"`
	// Reason and Details say why the stage fails.
	Reason  string            `json:"reason,omitempty"`
	Details *workflow.Details `json:"details,omitempty"`
}

// FindingsDoc counts open findings and groups the blocking ones by route.
type FindingsDoc struct {
	Open     int                 `json:"open"`
	Blocking map[string][]string `json:"blocking"`
}

// ClaimDoc is the current claim and how the asker judges its holder.
type ClaimDoc struct {
	ID          string    `json:"id"`
	Holder      string    `json:"holder"`
	Since       time.Time `json:"since"`
	Sha         string    `json:"sha"`
	StaleReason string    `json:"staleReason,omitempty"`
	Judgement   string    `json:"judgement"`
}

// PRDoc is the task's pull request.
type PRDoc struct {
	Number     int      `json:"number"`
	Available  bool     `json:"available"`
	Error      string   `json:"error,omitempty"`
	State      string   `json:"state,omitempty"`
	HeadSha    string   `json:"headSha,omitempty"`
	HeadAtShas []string `json:"headAtShas"`
}

// Build gathers the document. It reads the repository and, when in.PR is set,
// the forge; a forge failure is reported in the document, not returned.
func Build(ctx context.Context, in Input) (Doc, error) {
	t, v := in.Task, in.WF.View(in.Task, in.Head)
	d := Doc{
		Task:    TaskID{ID: v.ID, Short: v.Short, Slug: v.Slug},
		State:   StateDoc{Recorded: v.RecordedState, Effective: v.State},
		Head:    HeadDoc{Branch: v.Branch, Sha: in.Head, Worktree: worktreeOf(in.Worktrees, v.Branch)},
		Shas:    map[string]ShaDoc{},
		Budgets: in.WF.Budgets(t),
	}
	for state, sha := range t.Shas {
		if sha == "" {
			continue
		}
		st, err := head.Resolve(ctx, in.Repo, sha, in.Head)
		if err != nil {
			return Doc{}, err
		}
		d.Shas[state] = ShaDoc{Sha: sha, AtHead: !st.Stale, StaleReason: st.Reason}
	}
	d.Evals = []EvalDoc{}
	for _, r := range in.WF.EvalsAt(t, in.Head) {
		e := EvalDoc{Stage: r.Stage, Status: r.Status, Superseded: r.Superseded,
			Reason: r.Reason, Details: r.Details}
		if r.Record != nil {
			e.Record = &RecordDoc{ID: r.Record.ID, Verdict: r.Record.Verdict, Sha: r.Record.Sha, Actor: r.Record.Actor, Time: r.Record.Created,
				Spec: r.Record.Spec, Run: r.Record.Run, Evidence: r.Record.Evidence}
			st, err := head.Resolve(ctx, in.Repo, r.Record.Sha, in.Head)
			if err != nil {
				return Doc{}, err
			}
			e.StaleReason = st.Reason
		}
		d.Evals = append(d.Evals, e)
	}
	d.Findings = FindingsDoc{Open: v.OpenFindings, Blocking: map[string][]string{}}
	for _, f := range in.Findings {
		if f.Status != store.StatusOpen || !in.WF.Blocking(f.Severity) {
			continue
		}
		route, _ := f.Fields["route"].(string)
		if route == "" {
			route = "none"
		}
		d.Findings.Blocking[route] = append(d.Findings.Blocking[route], f.Short)
	}
	if c := t.Claim; c != nil {
		cd := &ClaimDoc{ID: c.ID, Holder: c.Holder, Since: c.Since, Sha: c.Sha}
		if c.Sha != "" {
			st, err := head.Resolve(ctx, in.Repo, c.Sha, in.Head)
			if err != nil {
				return Doc{}, err
			}
			cd.StaleReason = st.Reason
		}
		asker := claim.Holder{Machine: in.Machine}
		if in.Asker != nil {
			asker = *in.Asker
		}
		cd.Judgement = claim.Judge(asker, c.Holder, in.Start).String()
		d.Claim = cd
	}
	if t.PR > 0 {
		d.PR = in.pr(ctx, t)
	}
	return d, nil
}

// worktreeOf is the first worktree with branch whose folder has a .git entry.
// git's prunable mark is not enough: it is never set on a locked worktree.
func worktreeOf(wts []Worktree, branch string) string {
	if branch == "" {
		return ""
	}
	for _, w := range wts {
		if w.Branch != branch {
			continue
		}
		p := filepath.FromSlash(w.Path)
		if _, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			return p
		}
	}
	return ""
}

func (in Input) pr(ctx context.Context, t store.Task) *PRDoc {
	p := &PRDoc{Number: t.PR}
	if in.PR == nil {
		p.Error = ForgeUnavailable
		return p
	}
	f, err := in.PR(ctx, t.PR)
	if err != nil {
		p.Error = ForgeUnavailable
		return p
	}
	p.Available, p.State, p.HeadSha, p.HeadAtShas = true, f.State, f.HeadSHA, []string{}
	for state, sha := range t.Shas {
		if sha != "" && sha == f.HeadSHA {
			p.HeadAtShas = append(p.HeadAtShas, state)
		}
	}
	sort.Strings(p.HeadAtShas)
	return p
}
