package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	eventlog "github.com/AindriuB/rig-eventlog"

	"github.com/AindriuB/rig/internal/errcode"
)

// Finding statuses.
const (
	StatusOpen     = eventlog.StatusOpen
	StatusFixed    = eventlog.StatusFixed
	StatusWontfix  = eventlog.StatusWontfix
	StatusDeferred = eventlog.StatusDeferred
)

// validStatus reports whether s is a finding status.
func validStatus(s string) bool { return eventlog.ValidStatus(s) }

// Short id prefixes.
const (
	TaskPrefix    = "t-"
	FindingPrefix = "f-"
	NotePrefix    = "n-"
	EvalPrefix    = "e-"
)

// WorkflowRef names the workflow, and its version, a task was created under.
type WorkflowRef = eventlog.WorkflowRef

// Task is the state a task log folds to.
type Task = eventlog.Task

// External is a task's link to a tracker issue. SyncedAt, Rev and Snapshot
// come from the latest tracker snapshot.
type External = eventlog.External

// Finding is one review finding on a task.
type Finding = eventlog.Finding

// Resolution is how a finding was closed. Its Sha is the commit the closer
// claims fixes it.
type Resolution = eventlog.Resolution

// Note is an append-only record: a decision, what landed. Task is empty for
// a note that belongs to the repository.
type Note = eventlog.Note

// MaxSlug is the longest task slug.
const MaxSlug = 40

// NewTask is what CreateTask needs. Initial is the state the task starts in.
type NewTask struct {
	Slug string
	// DerivedSlug marks a slug the caller did not choose: CreateTask gives a
	// taken one a suffix instead of refusing it.
	DerivedSlug bool
	Title       string
	Body        string
	Branch      string
	Fields      map[string]any
	Workflow    WorkflowRef
	Initial     string
	// Parent is a task reference; CreateTask stores the parent's id.
	Parent string
	// External links the task to an issue. At most one task links an issue.
	External *External
	// Snapshot is the tracker's values for the owned fields.
	Snapshot map[string]any
	// SnapshotParent is the parent the tracker showed for the issue, recorded
	// in the snapshot. Parent is the parent task.
	SnapshotParent *TrackerParent
	// BranchTemplate, when set, is expanded ({short}, {slug}, {id}, {key})
	// into the task's Branch, replacing Branch.
	BranchTemplate string
}

// TaskFilter narrows Tasks. An empty States matches every state.
type TaskFilter struct {
	States []string
}

// NoteFilter narrows Notes. Task is a task reference; Limit 0 means no limit.
type NoteFilter struct {
	Task  string
	Kind  string
	Limit int
}

// Store is the port every backend implements.
type Store interface {
	// CreateTask starts a new task log.
	CreateTask(ctx context.Context, t NewTask) (Task, error)
	// Task resolves ref (full ULID, short id or slug) to a task.
	Task(ctx context.Context, ref string) (Task, error)
	// Tasks lists tasks, newest first.
	Tasks(ctx context.Context, filter TaskFilter) ([]Task, error)
	// Snapshot reads every task once, for a command that asks many questions.
	// It is not for deciding a write.
	Snapshot(ctx context.Context) (*Snapshot, error)
	// Update appends the events next returns, given the task as it is now.
	// next returns events with Kind and Data set; the store fills V, ID, Seq,
	// Time and Actor. If next returns an error, Update returns it and writes
	// nothing. A backend may call next more than once.
	Update(ctx context.Context, ref string, next func(Task, []Finding) ([]Event, error)) (Task, error)
	// UpdateEvents is Update that also returns the events it appended, as
	// stamped, in log order. A callback that returns none yields an empty slice.
	UpdateEvents(ctx context.Context, ref string, next func(Task, []Finding) ([]Event, error)) (Task, []Event, error)
	// UpdateLog is UpdateEvents whose callback is also given the log the
	// append commits against, in (seq, id) order. A backend that retries
	// calls next again with the new log.
	UpdateLog(ctx context.Context, ref string, next func(Task, []Finding, []Event) ([]Event, error)) (Task, []Event, error)
	// CreateTaskEvent is CreateTask that also returns the created event.
	CreateTaskEvent(ctx context.Context, t NewTask) (Task, Event, error)
	// AddNoteEvent is AddNote that also returns the note's event.
	AddNoteEvent(ctx context.Context, n Note) (Note, Event, error)
	// Events returns a task's log in (seq, id) order.
	Events(ctx context.Context, ref string) ([]Event, error)
	// Findings returns a task's findings in the order they were added.
	Findings(ctx context.Context, ref string) ([]Finding, error)
	// AddNote appends a note to its task's log, or to the repository log when
	// n.Task is empty. n.Task may be any task reference.
	AddNote(ctx context.Context, n Note) (Note, error)
	// Notes lists notes, newest first.
	Notes(ctx context.Context, filter NoteFilter) ([]Note, error)
}

// ErrNotFound reports a reference that matches nothing.
var ErrNotFound = errors.New("not found")

// ErrClaimHeld reports a claim written over a claim that is current. Nothing
// was written.
var ErrClaimHeld error = errcode.New(errcode.ClaimHeld, errors.New("claim held"))

// ErrClaimSuperseded reports an event that carries a claim id other than the
// task's current claim, or a take-over or release of a claim that is not
// current. Nothing was written.
var ErrClaimSuperseded error = errcode.New(errcode.ClaimSuperseded, errors.New("claim superseded"))

// CheckClaimID reports whether id may act under the task's current claim
// current ("" when the task has none). A non-empty id that is not current is
// ErrClaimSuperseded; an empty id while a claim is current is ErrClaimHeld;
// otherwise nil.
func CheckClaimID(current, id string) error {
	switch {
	case id != "" && id != current:
		return ErrClaimSuperseded
	case id == "" && current != "":
		return ErrClaimHeld
	}
	return nil
}

// ErrRepeat reports a write whose Options.Once key is already recorded: for a
// new task on any task's creating event, else on another event of the log it
// would append to. Nothing was written.
var ErrRepeat = errors.New("repeat")

// HasOnce reports whether an event of log other than a creating one carries
// the once key key. An empty key is never a repeat.
func HasOnce(log []Event, key string) bool {
	return slices.ContainsFunc(log, func(e Event) bool {
		return key != "" && e.Kind != KindCreated && e.Once == key
	})
}

// CreatedOnce reports whether log's creating event carries the once key key.
func CreatedOnce(log []Event, key string) bool {
	return slices.ContainsFunc(log, func(e Event) bool {
		return key != "" && e.Kind == KindCreated && e.Once == key
	})
}

// ErrLinked reports that CreateTask found a task already linked to the
// issue. The task returned with it is that task.
var ErrLinked = errors.New("issue already linked to a task")

// ErrAmbiguous reports a reference that matches more than one task.
var ErrAmbiguous = errors.New("ambiguous")

// AmbiguousError lists the task ids a reference matched.
type AmbiguousError struct {
	Ref     string
	Matches []string
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("%q is ambiguous: matches %s", e.Ref, strings.Join(e.Matches, ", "))
}

// Is makes errors.Is(err, ErrAmbiguous) true.
func (e *AmbiguousError) Is(target error) bool { return target == ErrAmbiguous }

// Options inject the clock and the actor into a backend.
type Options struct {
	Now   func() time.Time // nil: time.Now
	Actor string           // "": "unknown"
	Cause *Cause           // nil: events carry no cause
	Once  string           // "": events carry no once key; else a write whose log has it is a repeat (ErrRepeat)
	// Damaged, when set, is told the ref of each log that cannot be read and
	// so is left out. It may be told of one ref more than once.
	Damaged func(ref string)
	// Wrote, when set, is told the repository's git common dir after each
	// write call that moved a ref, outside the store lock.
	Wrote func(commonDir string)
}

// WithDefaults fills the zero fields of o.
func (o Options) WithDefaults() Options {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Actor == "" {
		o.Actor = "unknown"
	}
	if o.Damaged == nil {
		o.Damaged = func(string) {}
	}
	if o.Wrote == nil {
		o.Wrote = func(string) {}
	}
	return o
}
