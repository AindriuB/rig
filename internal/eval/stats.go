package eval

import (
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

// Stats judges every record of tasks by wf.
func Stats(wf *workflow.Workflow, tasks []store.Task, since *time.Time, ignore []string) Statistics {
	return Statistics{}
}
