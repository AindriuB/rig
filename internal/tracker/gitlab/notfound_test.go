//go:build !windows

package gitlab

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/AindriuB/rig/internal/tracker"
)

// Only glab's own report of an HTTP status decides; a number in a URL or a
// message does not.
func TestAuditD5GitLabStatus(t *testing.T) {
	network := func(n string) string {
		return `Get "https://gitlab.com/api/v4/projects/g%2Fn/issues/` + n + `": dial tcp: lookup gitlab.com: no such host`
	}
	for _, c := range []struct {
		name, stderr string
		want         error // nil: neither ErrNotFound nor ErrAuth
	}{
		{"network error, issue 404", network("404"), nil},
		{"network error, issue 401", network("401"), nil},
		{"network error, issue 403", network("403"), nil},
		{"server error naming 404", "glab: 500 failed to load issue 404 (HTTP 500)", nil},
		{"bare server error", "glab: HTTP 502", nil},
		{"404", "glab: 404 Not Found", tracker.ErrNotFound},
		{"404 with status", "glab: 404 Not found (HTTP 404)", tracker.ErrNotFound},
		{"404 without a JSON body", "glab: HTTP 404", tracker.ErrNotFound},
		{"401", "glab: 401 Unauthorized", tracker.ErrAuth},
		{"401 with status", "glab: 401 Unauthorized (HTTP 401)", tracker.ErrAuth},
		{"403 with status", "glab: 403 Forbidden (HTTP 403)", tracker.ErrAuth},
		{"403 without a message", "glab: HTTP 403", tracker.ErrAuth},
		{"status after another line", "a new glab is available\nglab: 404 Not found (HTTP 404)", tracker.ErrNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr, dir := newTracker(t, false)
			state, err := json.Marshal(fakeState{Stderr: c.stderr})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "state.json"), state, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err = tr.Issue(ctx, "404")
			if err == nil {
				t.Fatal("no error")
			}
			for _, sentinel := range []error{tracker.ErrNotFound, tracker.ErrAuth} {
				if got := errors.Is(err, sentinel); got != (sentinel == c.want) {
					t.Errorf("errors.Is(%v, %v) = %v", err, sentinel, got)
				}
			}
		})
	}
}
