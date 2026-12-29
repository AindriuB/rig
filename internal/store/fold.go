package store

import eventlog "github.com/AindriuB/rig-eventlog"

// SortEvents orders events by (Seq, ID), in place.
func SortEvents(events []Event) { eventlog.SortEvents(events) }

// Fold turns a log into the task, findings and notes it records. Events are
// applied in (Seq, ID) order whatever order they are given in. An event whose
// V or Kind this rig does not know, or whose payload does not parse, is
// skipped and counted. A log with no created event (the repository's notes
// log) folds to a zero Task.
func Fold(events []Event) (Task, []Finding, []Note, int) { return eventlog.Fold(events) }

func validReport(d TrackerReportData) bool { return eventlog.ValidReport(d) }

// ValidUsage reports whether d may be written.
func ValidUsage(d UsageData) bool { return eventlog.ValidUsage(d) }

func validPush(d TrackerPushData) bool { return eventlog.ValidPush(d) }

func findFinding(findings []Finding, ref string) int { return eventlog.FindFinding(findings, ref) }
