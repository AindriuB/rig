package trackersync

import (
	"context"
	"time"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/workflow"
)

// Link names the tracker a task's external link points at.
type Link struct {
	Kind, Host, Project string
}

// Input is everything a push needs. Task is the task the push starts from;
// Tree adds its subtree and DryRun writes nothing. The four funcs are
// helpers cmd/rig owns and trackersync cannot import.
type Input struct {
	Store          store.Store
	Workflow       *workflow.Workflow
	Tracker        tracker.Tracker
	Link           Link
	WithAcceptance bool
	CommonDir      func(context.Context) (string, error)
	Now            func() time.Time

	LinkMismatch func(*store.External, Link) string
	TreeViews    func([]workflow.TaskView) ([]workflow.TaskView, []int)
	OwnedValues  func(*workflow.Workflow, tracker.Issue, []string) map[string]any
	CheckKey     func(what, key string) error

	// OnMessage, when set, is called with each message as it arises, in
	// order. Result.Messages holds the same messages either way.
	OnMessage func(string)

	Task   string
	Tree   bool
	DryRun bool
}

// Result is the outcome of a push. Messages are the lines for stderr, each
// to be prefixed "rig <command>: ", in the order they arose. Refusals are
// set when the push was refused before any write.
type Result struct {
	Out      Out
	Failed   bool
	Messages []string
	Refusals []string
}

// StoreError marks an error that came from the store.
type StoreError struct{ Err error }

func (e *StoreError) Error() string { return e.Err.Error() }
func (e *StoreError) Unwrap() error { return e.Err }

// Payload is the exact set of fields a push sends for one task.
type Payload struct {
	Type       string   `json:"type,omitempty"`
	Title      string   `json:"title"`
	Body       string   `json:"body"`
	Acceptance []string `json:"acceptance,omitempty"`
	Labels     []string `json:"labels"`
	ParentKey  string   `json:"parentKey,omitempty"`
}

// Item is one task in `rig tracker push --json`. Status is created,
// linked (found by its marker), created-with-error, skipped, would-create or
// not-pushed.
type Item struct {
	Task    string   `json:"task"`
	Title   string   `json:"title"`
	Key     string   `json:"key,omitempty"`
	URL     string   `json:"url,omitempty"`
	Type    string   `json:"type,omitempty"`
	Parent  string   `json:"parent,omitempty"`
	Status  string   `json:"status"`
	Error   string   `json:"error,omitempty"`
	Payload *Payload `json:"payload,omitempty"`
}

// Out is `rig tracker push --json`.
type Out struct {
	DryRun    bool   `json:"dryRun,omitempty"`
	Pushed    []Item `json:"pushed"`
	Skipped   []Item `json:"skipped"`
	NotPushed []Item `json:"notPushed"`
}

// pushStep is one unlinked task a push will create an issue for.
type pushStep struct {
	task   store.Task
	depth  int
	typ    string // issue type to send; "" sends none
	marker string
	// parentTask is the id of the parent task whose issue this run creates.
	parentTask string
	// parentKey and parentType are the parent's issue when it is linked.
	parentKey, parentType string
	// resume marks a linked task whose parent attach may be incomplete: it
	// is verified or attached, never created.
	resume bool
}
