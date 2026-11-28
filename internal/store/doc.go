// Package store is rig's backend-neutral task store: the types a task log is
// made of, the fold that turns a log into a task, ids, finding dedupe, the
// merge of two logs, and the Store port that backends implement.
//
// A task is an append-only log of events. Everything else (state, fields,
// counters, findings, notes) is derived by folding that log in (seq, id)
// order. The package names no workflow and knows no git.
//
// The event model (events and payloads, Task, Finding, Note, the fold, merge,
// finding dedupe and the feed cursor) lives in github.com/AindriuB/rig-eventlog;
// this package aliases it, so the two can never disagree.
package store
