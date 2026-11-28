package store

import eventlog "github.com/AindriuB/rig-eventlog"

// DefaultKey is the key two findings share when they describe the same
// problem: severity, the path without any trailing ":line" (or ":line:col"),
// and the summary lower-cased with its whitespace collapsed, joined by "|".
func DefaultKey(severity, path, summary string) string {
	return eventlog.DefaultKey(severity, path, summary)
}

// FindOpenByKey returns the open finding with key, if there is one.
func FindOpenByKey(findings []Finding, key string) (Finding, bool) {
	return eventlog.FindOpenByKey(findings, key)
}
