// Package errcode names the stable codes rig's --json failures carry, and an
// error type that brings one up from any package.
package errcode

import (
	"errors"
	"fmt"
)

// Code is a stable, machine-readable failure code.
type Code string

// Top-level codes: why a command failed.
const (
	Usage            Code = "usage"
	UnknownTask      Code = "unknown-task"
	UnknownFinding   Code = "unknown-finding"
	UnknownNote      Code = "unknown-note"
	AmbiguousTask    Code = "ambiguous-task"
	WorkflowInvalid  Code = "workflow-invalid"
	NoTransition     Code = "no-transition"
	GateRefused      Code = "gate-refused"
	Conflict         Code = "conflict"
	ForgeUnavailable Code = "forge-unavailable"
	CapReached       Code = "cap-reached"
	ClaimHeld        Code = "claim-held"
	ClaimSuperseded  Code = "claim-superseded"
	HolderInvalid    Code = "holder-invalid"
	EvalRefused      Code = "eval-refused"
	ShaUnknown       Code = "sha-unknown"
	Other            Code = "error"
)

// Gate codes: why one gate failed. CapReached, ClaimHeld and ClaimSuperseded
// are shared with the top-level list.
const (
	HistoryUnreadable Code = "history-unreadable"
	FindingsOpen      Code = "findings-open"
	HeadMoved         Code = "head-moved"
	ShaMismatch       Code = "sha-mismatch"
	DependsWaiting    Code = "depends-waiting"
	FieldUnset        Code = "field-unset"
	CommandRefused    Code = "command-refused"
	GateInvalid       Code = "gate-invalid"
	EvidenceMissing   Code = "evidence-missing"
	EvidenceStale     Code = "evidence-stale"
	EvidenceFailed    Code = "evidence-failed"
)

// TopLevel lists the top-level codes.
func TopLevel() []Code {
	return []Code{Usage, UnknownTask, UnknownFinding, UnknownNote, AmbiguousTask, WorkflowInvalid, NoTransition,
		GateRefused, Conflict, ForgeUnavailable, CapReached, ClaimHeld, ClaimSuperseded,
		HolderInvalid, EvalRefused, ShaUnknown, Other}
}

// Gate lists the gate codes.
func Gate() []Code {
	return []Code{HistoryUnreadable, FindingsOpen, HeadMoved, ShaMismatch, DependsWaiting,
		FieldUnset, CapReached, CommandRefused, GateInvalid, EvidenceMissing,
		EvidenceStale, EvidenceFailed, ClaimHeld, ClaimSuperseded}
}

// Error is an error that carries a code.
type Error struct {
	Code Code
	Err  error
}

// New wraps err with code.
func New(code Code, err error) *Error { return &Error{Code: code, Err: err} }

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// Usagef is the usage error: a bad argument or argument value.
func Usagef(format string, args ...any) *Error {
	return New(Usage, fmt.Errorf(format, args...))
}

// Of returns the code of the first *Error in err's chain.
func Of(err error) (Code, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e.Code, true
	}
	return "", false
}
