//go:build !windows

package gitlab

import (
	"encoding/json"
	"errors"
	"net/url"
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
		{"404 for the issue", "glab: 404 Not found (HTTP 404)", tracker.ErrNotFound},
		{"404 for the project", "glab: 404 Project Not Found (HTTP 404)", nil},
		{"404 without a JSON message", "glab: HTTP 404", nil},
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
				if got := errors.Is(err, sentinel); got != errors.Is(c.want, sentinel) {
					t.Errorf("errors.Is(%v, %v) = %v", err, sentinel, got)
				}
			}
		})
	}
}

// errorsBody is what glab 1.133.0 prints for an answer of only {"errors":[...]}.
func errorsBody(status int) fakeFailure {
	return fakeFailure{Status: status, Stdout: `{"errors":[{"message":"no"}]}`, Stderr: "glab: no"}
}

// A 404 means a missing issue only on the request that reads the issue; 401 and
// 403 mean a failed login on any request.
func TestAuditD5GitLabOtherRequests(t *testing.T) {
	project := "projects/" + url.PathEscape(fakeProject)
	const gone = "glab: 404 Not found (HTTP 404)"
	issue := func(tr *Tracker, key string) error { _, err := tr.Issue(ctx, key); return err }
	for _, c := range []struct {
		name, endpoint string
		answer         fakeFailure
		call           func(*Tracker) error
		want           error // nil: neither ErrNotFound nor ErrAuth
	}{
		{"graphql bare", "graphql", fakeFailure{Stderr: "glab: HTTP 404"},
			func(tr *Tracker) error { return issue(tr, "1") }, nil},
		{"graphql, GitLab's 404", "graphql", fakeFailure{Stderr: gone},
			func(tr *Tracker) error { return issue(tr, "1") }, nil},
		// glab reports no status for an errors-only body; --include does.
		{"graphql errors body, 404", "graphql", errorsBody(404),
			func(tr *Tracker) error { return issue(tr, "epic-1") }, nil},
		{"graphql errors body, 401", "graphql", errorsBody(401),
			func(tr *Tracker) error { return issue(tr, "epic-1") }, tracker.ErrAuth},
		{"graphql errors body, 403", "graphql", errorsBody(403),
			func(tr *Tracker) error { return issue(tr, "epic-1") }, tracker.ErrAuth},
		{"graphql errors body, 200", "graphql", errorsBody(200),
			func(tr *Tracker) error { return issue(tr, "epic-1") }, tracker.ErrNotFound},
		{"graphql errors body, 500", "graphql", errorsBody(500),
			func(tr *Tracker) error { return issue(tr, "epic-1") }, nil},
		{"graphql errors body, 429", "graphql", errorsBody(429),
			func(tr *Tracker) error { return issue(tr, "epic-1") }, nil},
		{"issue errors body, 401", project + "/issues/1", errorsBody(401),
			func(tr *Tracker) error { return issue(tr, "1") }, tracker.ErrAuth},
		{"project lookup", project, fakeFailure{Stderr: gone},
			func(tr *Tracker) error { return issue(tr, "1") }, nil},
		{"note post", project + "/issues/1/notes", fakeFailure{Stderr: gone},
			func(tr *Tracker) error { _, err := tr.Comment(ctx, "1", tracker.Comment{Body: "x"}); return err }, nil},
		{"graphql 401", "graphql", fakeFailure{Stderr: "glab: HTTP 401"},
			func(tr *Tracker) error { return issue(tr, "1") }, tracker.ErrAuth},
		{"project lookup 403", project, fakeFailure{Stderr: "glab: 403 Forbidden (HTTP 403)"},
			func(tr *Tracker) error { return issue(tr, "1") }, tracker.ErrAuth},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr, dir := newTracker(t, true)
			b, err := os.ReadFile(filepath.Join(dir, "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			var st fakeState
			if err := json.Unmarshal(b, &st); err != nil {
				t.Fatal(err)
			}
			st.Fail = map[string]fakeFailure{c.endpoint: c.answer}
			if b, err = json.Marshal(st); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "state.json"), b, 0o600); err != nil {
				t.Fatal(err)
			}
			err = c.call(tr)
			if err == nil {
				t.Fatal("no error")
			}
			for _, sentinel := range []error{tracker.ErrNotFound, tracker.ErrAuth} {
				if got := errors.Is(err, sentinel); got != errors.Is(c.want, sentinel) {
					t.Errorf("errors.Is(%v, %v) = %v", err, sentinel, got)
				}
			}
		})
	}
}

func TestAuditD5GitLabMissingIssue(t *testing.T) {
	tr, _ := newTracker(t, true)
	_, cerr := tr.Comment(ctx, "99", tracker.Comment{Body: "x"})
	_, serr := tr.SetStatus(ctx, "99", "closed")
	_, kerr := tr.Children(ctx, "99")
	for name, err := range map[string]error{"Comment": cerr, "SetStatus": serr, "Children": kerr} {
		if !errors.Is(err, tracker.ErrNotFound) {
			t.Errorf("%s = %v, want ErrNotFound", name, err)
		}
	}
}
