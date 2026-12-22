package jira

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/tracker"
)

const jiraMissing = `{"errorMessages":["Issue does not exist or you do not have permission to see it."],"errors":{}}`

// answering returns an adapter whose site answers each path in bodies with 404
// and that body, and the Server serverInfo otherwise.
func answering(t *testing.T, api string, bodies map[string]string) *Adapter {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[r.URL.Path]
		if !ok && r.URL.Path == "/wrong/rest/api/2/serverInfo" {
			_, _ = w.Write([]byte(`{"deploymentType":"Server"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	a, err := New(Config{Site: srv.URL + "/wrong", Token: token, API: api, Project: "RIG", HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// checkAddress fails unless err blames the address at path rather than the issue.
func checkAddress(t *testing.T, err error, path string) {
	t.Helper()
	if err == nil || errors.Is(err, tracker.ErrNotFound) {
		t.Fatalf("err = %v, want an error that is not ErrNotFound", err)
	}
	for _, want := range []string{path, "tracker.url"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestAuditD5JiraForeign404(t *testing.T) {
	path := "/wrong/rest/api/2/issue/RIG-1"
	for name, body := range map[string]string{
		"HTML page":       "<html><body>Oops, you've found a dead link.</body></html>",
		"empty body":      "",
		"other JSON":      `{"message":"null for uri: x","status-code":404}`,
		"empty Jira JSON": `{"errorMessages":[],"errors":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			a := answering(t, "v2", map[string]string{path: body, "/wrong/rest/api/2/field": "", "/wrong/rest/api/2/project/RIG": body})
			a.cfg.EpicField = "customfield_1"
			_, err := a.Issue(ctx, "RIG-1")
			checkAddress(t, err, path)
			_, err = a.CheckProject(ctx)
			checkAddress(t, err, "/wrong/rest/api/2/project/RIG")
		})
	}
}

// A lookup made before the issue is read says nothing about the issue.
func TestAuditD5JiraLookup404(t *testing.T) {
	for _, c := range []struct{ name, api, path string }{
		{"dialect", "auto", "/wrong/rest/api/2/serverInfo"},
		{"epic field", "v2", "/wrong/rest/api/2/field"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := answering(t, c.api, map[string]string{c.path: jiraMissing}).Issue(ctx, "RIG-1")
			checkAddress(t, err, c.path)
		})
	}
}
