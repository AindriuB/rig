package eval

import (
	"maps"
	"slices"
	"time"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

// StageStats is what one declared stage rejected.
type StageStats struct {
	Stage     string         `json:"stage"`
	Records   int            `json:"records"`
	Tasks     int            `json:"tasks"`
	Rejected  int            `json:"rejected"`
	Ignored   int            `json:"ignored"`
	HadPassed map[string]int `json:"hadPassed"`
}

// Statistics is the eval records of a repository, by stage.
type Statistics struct {
	Since      *string        `json:"since"`
	Stages     []StageStats   `json:"stages"`
	Undeclared map[string]int `json:"undeclared"`
}

// Stats judges every record of tasks by wf, the workflow in effect now. since
// limits which records and rejections are counted, not the passes before them.
// A record with a verdict in ignore is left out as if it were not in the log.
func Stats(wf *workflow.Workflow, tasks []store.Task, since *time.Time, ignore []string) Statistics {
	out := Statistics{Stages: []StageStats{}, Undeclared: map[string]int{}}
	if since != nil {
		v := since.UTC().Format(time.RFC3339)
		out.Since = &v
	}
	stages := map[string]*StageStats{}
	for _, name := range slices.Sorted(maps.Keys(wf.Evals)) {
		stages[name] = &StageStats{Stage: name, HadPassed: map[string]int{}}
	}
	for _, t := range tasks {
		countTask(wf, t.Evals, since, ignore, stages, out.Undeclared)
	}
	for _, name := range slices.Sorted(maps.Keys(stages)) {
		out.Stages = append(out.Stages, *stages[name])
	}
	return out
}

// countTask adds one task's records, which are in log order.
func countTask(wf *workflow.Workflow, log []store.Eval, since *time.Time, ignore []string,
	stages map[string]*StageStats, undeclared map[string]int) {
	type at struct{ stage, sha string }
	// passed holds, for each stage and commit so far, whether the newest
	// record passes; rejected the commits a stage has already rejected.
	passed, rejected := map[at]bool{}, map[at]bool{}
	counted := map[string]bool{}
	for _, e := range log {
		inTime := since == nil || !e.Created.Before(*since)
		s, ok := wf.EvalStage(e.Stage)
		if !ok || !slices.Contains(s.Verdicts, e.Verdict) {
			if inTime {
				undeclared[e.Stage]++
			}
			continue
		}
		st := stages[e.Stage]
		if slices.Contains(ignore, e.Verdict) {
			if inTime {
				st.Ignored++
			}
			continue
		}
		if inTime {
			st.Records++
			if !counted[e.Stage] {
				counted[e.Stage] = true
				st.Tasks++
			}
		}
		key := at{e.Stage, e.Sha}
		if !slices.Contains(s.Pass, e.Verdict) && !rejected[key] {
			rejected[key] = true
			if inTime {
				st.Rejected++
				for other := range stages {
					if other != e.Stage && passed[at{other, e.Sha}] {
						st.HadPassed[other]++
					}
				}
			}
		}
		passed[key] = s.PassesAlone(e)
	}
}
