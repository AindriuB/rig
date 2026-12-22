package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

// AC6: behind a proxy that answers a bare 404 every task fails; only GitLab's
// own 404 for an issue is gone.
func TestAuditD5RefreshGitLabBare404(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stub glab is a shell script")
	}
	bin := t.TempDir()
	script := `#!/bin/sh
dir=$(dirname "$0")
if [ -f "$dir/proxy" ]; then echo 'glab: HTTP 404' >&2; exit 1; fi
case "$*" in
*graphql) cat >/dev/null; echo '{"data":{"project":{"workItemTypes":{"nodes":[]}}}}' ;;
*/issues/2) if [ -f "$dir/deleted" ]; then echo '{"message":"404 Not found"}'; echo 'glab: 404 Not found (HTTP 404)' >&2; exit 1; fi
  echo '{"iid":2,"title":"two","state":"opened"}' ;;
*/issues/1) echo '{"iid":1,"title":"one","state":"opened"}' ;;
*) echo "stub: unexpected: $*" >&2; exit 99 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "glab"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e := newTrkEnv(t, map[string]any{"kind": "gitlab", "url": "https://gitlab.com", "project": "grp/proj"})
	e.a.tracker = nil // the real adapter, over the stub glab
	for _, key := range []string{"1", "2"} {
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
	flag := func(name string) {
		if err := os.WriteFile(filepath.Join(bin, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	flag("deleted")
	if code, got := statuses(); code != 0 || !slices.Equal(got, []string{"gone", "unchanged"}) {
		t.Fatalf("one deleted issue: exit %d %v: %s", code, got, e.err.String())
	}
	flag("proxy")
	if code, got := statuses(); code != 2 || !slices.Equal(got, []string{"error", "error"}) {
		t.Fatalf("bare 404: exit %d %v: %s", code, got, e.err.String())
	}
}
