package workflow

import (
	"fmt"

	"github.com/AindriuB/rig/internal/store"
)

// Stranded is a task a workflow file leaves with nowhere to go.
type Stranded struct {
	Task   string `json:"task"`
	Short  string `json:"short"`
	Slug   string `json:"slug"`
	State  string `json:"state"`
	Reason string `json:"reason"`
}

// Strands returns the tasks next strands: those whose state next lacks, or
// whose state is not final in next and has no transition out of it. The
// caller passes only tasks that are not final now.
func (next *Workflow) Strands(tasks []store.Task) []Stranded {
	var out []Stranded
	for _, t := range tasks {
		s, ok := next.States[t.State]
		reason := ""
		switch {
		case !ok:
			reason = fmt.Sprintf("state %q is not in the new workflow", t.State)
		case !s.Final && len(next.Transitions(t.State)) == 0:
			reason = fmt.Sprintf("state %q has no move out in the new workflow", t.State)
		default:
			continue
		}
		out = append(out, Stranded{Task: t.ID, Short: t.Short, Slug: t.Slug, State: t.State, Reason: reason})
	}
	return out
}
