package task

import (
	"context"

	"github.com/AindriuB/rig/internal/store"
)

// RecordUsage is not written yet.
func RecordUsage(_ context.Context, _ store.Store, _ string, _ store.UsageData) (store.Task, bool, error) {
	return store.Task{}, false, nil
}

// UsageRows is not written yet.
func UsageRows(_ []store.UsageData) [][]string { return nil }
