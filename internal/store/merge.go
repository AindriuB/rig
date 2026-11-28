package store

import eventlog "github.com/AindriuB/rig-eventlog"

// Merge returns the union of two logs of the same task, keyed by event id and
// ordered by (Seq, ID). It is commutative: Merge(a, b) equals Merge(b, a).
// Two events with the same id should be identical; if they are not, the one
// whose JSON sorts first is kept, so the choice does not depend on order.
func Merge(a, b []Event) []Event { return eventlog.Merge(a, b) }
