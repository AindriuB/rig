package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/secret"
)

// AC6: a wrong path in tracker.url fails every task; only an issue Jira says is
// missing is gone.
func TestAuditD5RefreshWrongJiraPath(t *testing.T) {
	for _, api := range []string{"auto", "v2"} {
		t.Run(api, func(t *testing.T) {
			missing := map[string]bool{}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				answer := func(status int, v any) {
					w.WriteHeader(status)
					_ = json.NewEncoder(w).Encode(v)
				}
				key, isIssue := strings.CutPrefix(r.URL.Path, "/rest/api/2/issue/")
				switch {
				case r.URL.Path == "/rest/api/2/serverInfo":
					answer(200, map[string]string{"deploymentType": "Server"})
				case r.URL.Path == "/rest/api/2/field":
					answer(200, []any{})
				case isIssue && missing[key]:
					answer(404, map[string]any{"errorMessages": []string{"Issue does not exist or you do not have permission to see it."}})
				case isIssue:
					answer(200, map[string]any{"key": key, "fields": map[string]any{"summary": "About " + key}})
				default:
					w.Header().Set("Content-Type", "text/html")
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte("<html>no such page</html>"))
				}
			}))
			t.Cleanup(srv.Close)
			cfg := func(url string) map[string]any {
				return map[string]any{"kind": "jira", "url": url, "project": "RIG", "jira": map[string]any{"api": api}}
			}
			e := newTrkEnv(t, cfg(srv.URL))
			e.a.tracker = nil // the real adapter, over the test server's client
			e.a.httpClient = srv.Client()
			account := "jira:" + strings.TrimPrefix(srv.URL, "https://")
			if err := e.stores[storeKeychain].Set(ctx, account, secret.Secret{User: "me@example.com", Token: "t"}); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"RIG-1", "RIG-2"} {
				if code := e.run("tracker", "pull", key); code != 0 {
					t.Fatalf("pull %s: exit %d: %s", key, code, e.err.String())
				}
			}
			statuses := func() (int, []string) {
				var out refreshed
				code := e.json(&out, "tracker", "refresh", "--all")
				var got []string
				for _, r := range out.Tasks {
					got = append(got, r.Status)
				}
				slices.Sort(got)
				return code, got
			}

			missing["RIG-2"] = true
			if code, got := statuses(); code != 0 || !slices.Equal(got, []string{"gone", "unchanged"}) {
				t.Fatalf("one deleted issue: exit %d %v: %s", code, got, e.err.String())
			}

			e.globalConfig(map[string]any{"tracker": cfg(srv.URL + "/wrong")})
			if code, got := statuses(); code != 2 || !slices.Equal(got, []string{"error", "error"}) {
				t.Fatalf("wrong path: exit %d %v: %s", code, got, e.err.String())
			}
		})
	}
}
