package store

import eventlog "github.com/AindriuB/rig-eventlog"

// Version is the event format this rig writes and reads. A reader skips an
// event whose V it does not know.
const Version = eventlog.Version

// Event kinds. A reader skips a kind it does not know.
const (
	KindCreated       = eventlog.KindCreated
	KindTransition    = eventlog.KindTransition
	KindField         = eventlog.KindField
	KindCount         = eventlog.KindCount
	KindFinding       = eventlog.KindFinding
	KindFindingStatus = eventlog.KindFindingStatus
	KindNote          = eventlog.KindNote
	KindParent        = eventlog.KindParent
	KindExternal      = eventlog.KindExternal
	KindTrackerSync   = eventlog.KindTrackerSync
	KindTrackerReport = eventlog.KindTrackerReport
	KindTrackerPush   = eventlog.KindTrackerPush
	KindEval          = eventlog.KindEval
	KindClaim         = eventlog.KindClaim
	KindUsage         = eventlog.KindUsage
)

// Event is one line of a task log. Events are ordered by (Seq, ID); Seq counts
// from 1 within a log and ID is a ULID, unique across writers.
type Event = eventlog.Event

// Cause records what made a write: the event a hook ran for, the hook, and
// how many hook writes deep the chain is.
type Cause = eventlog.Cause

// NewEvent returns an event of kind with data marshalled as its payload, for
// an Update callback to return. The store fills V, ID, Seq, Time and Actor.
func NewEvent(kind string, data any) (Event, error) { return eventlog.NewEvent(kind, data) }

// CreatedData is the payload of the first event in a task log. The task's id
// is the event's id.
type CreatedData = eventlog.CreatedData

// ParentData sets a task's parent: a task id, or "" to clear it.
type ParentData = eventlog.ParentData

// ExternalData links a task to an issue in a tracker. Owned lists the rig
// fields the tracker owns; Type is the tracker's own level label; ParentKey is
// the issue's parent when that parent has no task yet, or, when the parent has
// a task, the parent key push confirmed attached. An external event whose
// Kind and Key are both empty clears the task's link and drops its snapshot;
// Stamp refuses it on a task that is not linked, and refuses an event with only
// one of Kind and Key.
type ExternalData = eventlog.ExternalData

// TrackerSyncData is a snapshot of the owned fields as the tracker last gave
// them, and the tracker's revision.
type TrackerSyncData = eventlog.TrackerSyncData

// TrackerParent is the parent a tracker showed for the issue Child: Issue when
// it is an issue of the same tracker and project, else Foreign.
type TrackerParent = eventlog.TrackerParent

// ValidTrackerParent reports whether d may be written.
func ValidTrackerParent(d TrackerParent) bool { return eventlog.ValidTrackerParent(d) }

// TrackerReportData records what `rig tracker report` sent to the issue Key of
// a tracker of Kind. Status and Comment are set only for a part that was sent;
// the comment is recorded by a digest of its body, never the body itself.
type TrackerReportData = eventlog.TrackerReportData

// ReportStatus is a status change a report sent.
type ReportStatus = eventlog.ReportStatus

// ReportComment is a comment a report sent: its template kind (pr, state or
// summary), the id the tracker gave it, and the hex SHA-256 of its body.
type ReportComment = eventlog.ReportComment

// TrackerPushData is a record `rig tracker push` writes in one of two shapes.
// Without Key it is the intent written before an issue is created: the marker
// label the issue will carry, and the tracker it goes to. A task with an
// intent and no link may already have an issue on the tracker; a retry finds
// it by the marker. With Key it is written in the same update as the link
// event it follows, and names the issue push linked: it marks that link as
// push's own. Parent, meaningful only with Key, is the parent issue key push
// confirmed attached; fold sets the link's ParentKey from it when the link is
// the same kind, host and key. Attach, also only with Key, is the parent key a
// create tried and failed to attach the issue to; it changes nothing on fold,
// and a later record with Parent closes it. Push owns a link only when such a
// record has the Seq after the link event and the same Time (one update).
type TrackerPushData = eventlog.TrackerPushData

// TransitionData moves a task from one state to another. Sha, PR and Reason
// are recorded when the move carries them.
type TransitionData = eventlog.TransitionData

// FieldData sets one field. The names "title" and "body" set the task's
// Title and Body; every other name goes into Fields.
type FieldData = eventlog.FieldData

// CountData adds By to a counter.
type CountData = eventlog.CountData

// FindingData records a new finding. The store fills ID, Short and Key when
// they are empty.
type FindingData = eventlog.FindingData

// FindingStatusData sets a finding's status. Finding is the finding's id; the
// store accepts its short id and writes the full one. A close may carry the
// claimed commit and a reason; Amends names the close they are added to.
type FindingStatusData = eventlog.FindingStatusData

// NoteData records a note. The store fills ID and Short when they are empty.
type NoteData = eventlog.NoteData

// Claim actions.
const (
	ClaimActionClaim    = eventlog.ClaimActionClaim
	ClaimActionTakeOver = eventlog.ClaimActionTakeOver
	ClaimActionRelease  = eventlog.ClaimActionRelease
)

// EvalData records an evaluation result bound to a commit. The store fills ID
// and Short when they are empty. Claim, when set, fences the write.
type EvalData = eventlog.EvalData

// Eval is an evaluation result on a task.
type Eval = eventlog.Eval

// Flake records a test that failed and was dispositioned in an eval.
type Flake = eventlog.Flake

// Skip records skipped tests and why.
type Skip = eventlog.Skip

// ClaimData claims, takes over or releases a task. The store fills ID when
// it is empty on a claim or take-over.
type ClaimData = eventlog.ClaimData

// Claim is a task's current claim.
type Claim = eventlog.Claim

// UsageData is the token usage of one model in one session or subagent, as a
// total so far. Compare two with reflect.DeepEqual.
type UsageData = eventlog.UsageData

// UsageTokens counts tokens; nil means "not reported".
type UsageTokens = eventlog.UsageTokens
