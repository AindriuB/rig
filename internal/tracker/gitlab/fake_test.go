//go:build !windows

package gitlab

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The fake glab is this test binary re-run through a /bin/sh shim, so it can
// keep state (issues, notes) in a file and read the stdin JSON. It serves the
// calls recorded in the package comment and logs every call to a file.

const fakeProject = "grp/sub/proj"

type fakeIssue struct {
	IID       int64    `json:"iid"`
	WebURL    string   `json:"web_url"`
	Title     string   `json:"title"`
	State     string   `json:"state"`
	Labels    []string `json:"labels"`
	IssueType string   `json:"issue_type"`
	Updated   string   `json:"updated_at"`
	Parent    int64    `json:"parent_iid"`
	// ParentEpic is the iid of a group epic that is this issue's parent.
	ParentEpic int64 `json:"parent_epic"`
	// ParentURL is the web URL of an epic's own parent epic.
	ParentURL string `json:"parent_url"`
}

type fakeState struct {
	Hierarchy bool   `json:"hierarchy"`
	Group     bool   `json:"group"`
	Epics     bool   `json:"epics"`
	NoAuth    bool   `json:"noauth"`
	GQLFail   bool   `json:"gqlfail"`
	TypesFail bool   `json:"typesfail"`
	FailLabel string `json:"faillabel"`
	FailNew   bool   `json:"failnew"`
	// FailEpicRead fails the epic read-back once an epic exists.
	FailEpicRead bool        `json:"failepicread"`
	Labels       []string    `json:"labels"`
	BaseURL      string      `json:"base_url"`
	Counter      int         `json:"counter"`
	Issues       []fakeIssue `json:"issues"`
	// Group epics (iid is group-scoped, so 1 may also be a project issue) and
	// labels created in the group.
	EpicItems   []fakeIssue `json:"epic_items"`
	GroupLabels []string    `json:"group_labels"`
	// Foreign is a work item of another group that the epic search returns.
	Foreign []fakeIssue `json:"foreign"`
	// Stderr, when set, is what every call prints before it exits 1.
	Stderr string `json:"stderr"`
	// Fail maps an endpoint to the answer every call to it gets.
	Fail map[string]fakeFailure `json:"fail"`
}

type fakeFailure struct {
	// Status is what --include reports; 0 prints no status line, as an older glab might.
	Status int    `json:"status"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

type fakeCall struct {
	Args      []string `json:"args"`
	Stdin     string   `json:"stdin"`
	TokenSeen bool     `json:"token_seen"`
}

func epicURL(iid int64) string {
	return "https://gitlab.example/groups/" + fakeGroup + "/-/epics/" + strconv.FormatInt(iid, 10)
}

const fakeGroup = "grp/sub"

func issueURL(iid int64) string {
	return "https://gitlab.example/" + fakeProject + "/-/issues/" + strconv.FormatInt(iid, 10)
}

// TestFakeGlab is the fake glab's body. It does nothing unless the shim runs it.
func TestFakeGlab(t *testing.T) {
	dir := os.Getenv("RIG_FAKE_GLAB_DIR")
	if dir == "" {
		t.Skip("only runs as the fake glab")
	}
	os.Exit(fakeGlab(dir, os.Args[slices.Index(os.Args, "--")+1:]))
}

func fakeGlab(dir string, args []string) int {
	stdin := ""
	var fields []string
	var endpoint, method string
	var usesInput, include bool
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "api":
		case "--include":
			include = true
		case "--hostname", "--header":
			i++
		case "-X":
			i++
			method = args[i]
		case "-f":
			i++
			fields = append(fields, args[i])
		case "--input":
			i++
			usesInput = true
		default:
			endpoint = a
		}
	}
	if usesInput {
		b, _ := io.ReadAll(os.Stdin)
		stdin = string(b)
	}
	_, token := os.LookupEnv("RIG_JIRA_TOKEN")
	line, _ := json.Marshal(fakeCall{Args: args, Stdin: stdin, TokenSeen: token})
	f, _ := os.OpenFile(filepath.Join(dir, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	_, _ = fmt.Fprintf(f, "%s\n", line)
	_ = f.Close()

	var st fakeState
	b, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	_ = json.Unmarshal(b, &st)
	save := func() {
		b, _ := json.Marshal(st)
		_ = os.WriteFile(filepath.Join(dir, "state.json"), b, 0o644)
	}
	fail := func(msg string) int { fmt.Fprintln(os.Stderr, msg); return 1 }
	find := func(iid int64) *fakeIssue {
		for i := range st.Issues {
			if st.Issues[i].IID == iid {
				return &st.Issues[i]
			}
		}
		return nil
	}
	field := func(k string) string {
		for _, f := range fields {
			if v, ok := strings.CutPrefix(f, k+"="); ok {
				return v
			}
		}
		return ""
	}
	// head is what --include puts on stdout before the body.
	head := func(status int) {
		if include && status != 0 {
			fmt.Printf("HTTP/2.0 %d %s\nContent-Type: application/json\r\n\r\n", status, http.StatusText(status))
		}
	}
	out := func(v any) int { head(200); b, _ := json.Marshal(v); fmt.Println(string(b)); return 0 }

	if st.Stderr != "" {
		return fail(st.Stderr)
	}
	if a, ok := st.Fail[endpoint]; ok {
		head(a.Status)
		fmt.Println(a.Stdout)
		return fail(a.Stderr)
	}
	if st.NoAuth {
		return fail("glab: 401 Unauthorized (HTTP 401)")
	}
	base := "projects/" + url.PathEscape(fakeProject) + "/issues"
	switch {
	case endpoint == "user":
		return out(map[string]string{"username": "tester"})
	case endpoint == "projects/"+url.PathEscape(fakeProject) && method == "GET":
		u := st.BaseURL
		if u == "" {
			u = "https://gitlab.example/" + fakeProject
		}
		return out(map[string]string{"web_url": u})
	case endpoint == "projects/"+url.PathEscape(fakeProject)+"/labels" && method == "POST":
		name := field("name")
		if name == st.FailLabel {
			return fail("glab: 500 label boom")
		}
		if slices.Contains(st.Labels, name) {
			return fail("glab: 409 Label already exists")
		}
		st.Labels = append(st.Labels, name)
		save()
		return out(map[string]string{"name": name, "color": field("color")})
	case endpoint == "groups/"+url.PathEscape(fakeGroup)+"/labels" && method == "POST":
		name := field("name")
		if slices.Contains(st.GroupLabels, name) {
			return fail("glab: 409 Label already exists")
		}
		st.GroupLabels = append(st.GroupLabels, name)
		save()
		return out(map[string]string{"name": name, "color": field("color")})
	case strings.HasPrefix(endpoint, "groups/") || strings.Contains(endpoint, "epic"):
		return fail("fake glab: REST call to a group or epic: " + endpoint)
	case endpoint == "graphql":
		return fakeGraphQL(&st, stdin, out)
	case endpoint == base && method == "GET":
		var res []fakeIssue
		for _, is := range st.Issues {
			if l := field("labels"); l != "" && !slices.Contains(is.Labels, l) {
				continue
			}
			res = append(res, is)
		}
		if n, err := strconv.Atoi(field("per_page")); err == nil && len(res) > n {
			res = res[:n]
		}
		return out(res)
	case strings.HasPrefix(endpoint, base+"/"):
		rest := strings.TrimPrefix(endpoint, base+"/")
		iidStr, sub, _ := strings.Cut(rest, "/")
		iid, err := strconv.ParseInt(iidStr, 10, 64)
		if err != nil || find(iid) == nil {
			fmt.Println(`{"message":"404 Not found"}`)
			return fail("glab: 404 Not found (HTTP 404)")
		}
		is := find(iid)
		switch {
		case sub == "" && method == "GET" && st.FailNew && iid > 100:
			return fail("glab: 500 read boom")
		case sub == "" && method == "GET":
			return out(is)
		case sub == "" && method == "PUT":
			st.Counter++
			is.Updated = "2026-01-01T00:00:" + fmt.Sprintf("%02d", st.Counter) + "Z"
			if field("state_event") == "close" {
				is.State = "closed"
			} else {
				is.State = "opened"
			}
			save()
			return out(is)
		case sub == "notes" && method == "POST":
			st.Counter++
			save()
			return out(map[string]any{"id": 100 + st.Counter})
		}
	}
	return fail("fake glab: unexpected call " + strings.Join(args, " "))
}

func fakeGraphQL(st *fakeState, stdin string, out func(any) int) int {
	if st.TypesFail && strings.Contains(stdin, "RigTypes") {
		fmt.Println(`{"errors":[{"message":"Field workItemTypes doesn't exist"}]}`)
		fmt.Fprintln(os.Stderr, "glab: Field workItemTypes doesn't exist")
		return 1
	}
	if st.GQLFail {
		// Real glab exits 1 on a GraphQL errors array: message on stderr, body on stdout.
		body := `{"errors":[{"message":"Field 'widgetDefinitions' doesn't exist on type 'WorkItemType'"}]}`
		fmt.Println(body)
		fmt.Fprintln(os.Stderr, "glab: Field 'widgetDefinitions' doesn't exist on type 'WorkItemType'")
		return 1
	}
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.Unmarshal([]byte(stdin), &req)
	switch {
	case strings.Contains(req.Query, "RigTypes"):
		proj := map[string]any{"nodes": []any{
			map[string]string{"id": "gid://gitlab/WorkItems::Type/1", "name": "Issue"},
			map[string]string{"id": "gid://gitlab/WorkItems::Type/5", "name": "Task"},
			map[string]string{"id": "gid://gitlab/WorkItems::Type/9", "name": "Incident"},
		}}
		if st.Epics {
			proj["nodes"] = append(proj["nodes"].([]any), map[string]string{"id": "gid://gitlab/WorkItems::Type/8", "name": "Epic"})
		}
		p := map[string]any{"workItemTypes": proj}
		if st.Group {
			g := map[string]any{"fullPath": "grp/sub", "workItemTypes": map[string]any{"nodes": []any{}}}
			if st.Epics {
				g["workItemTypes"] = map[string]any{"nodes": []any{map[string]string{"id": "gid://gitlab/WorkItems::Type/8", "name": "Epic"}}}
			}
			p["group"] = g
		}
		return out(map[string]any{"data": map[string]any{"project": p}})
	case strings.Contains(req.Query, "RigGroup("):
		p := map[string]any{"group": nil}
		if st.Group {
			p["group"] = map[string]string{"fullPath": fakeGroup}
		}
		return out(map[string]any{"data": map[string]any{"project": p}})
	case strings.Contains(req.Query, "RigEpicRead"):
		if st.FailEpicRead && len(st.EpicItems) > 0 {
			fmt.Fprintln(os.Stderr, "glab: 500 epic read boom")
			return 1
		}
		nodes := []any{}
		for _, e := range st.EpicItems {
			if strconv.FormatInt(e.IID, 10) != fmt.Sprint(req.Variables["iid"]) {
				continue
			}
			lbls := []any{}
			for _, l := range e.Labels {
				lbls = append(lbls, map[string]string{"title": l})
			}
			kids := []any{}
			for _, k := range st.Issues {
				if k.ParentEpic == e.IID {
					kids = append(kids, map[string]any{"iid": strconv.FormatInt(k.IID, 10), "webUrl": k.WebURL, "title": k.Title,
						"workItemType": map[string]string{"name": "Issue"}})
				}
			}
			state := "OPEN"
			if e.State == "closed" {
				state = "CLOSED"
			}
			hierarchy := map[string]any{"type": "HIERARCHY", "children": map[string]any{"nodes": kids}}
			if e.ParentURL != "" {
				hierarchy["parent"] = map[string]any{"iid": e.ParentURL[strings.LastIndex(e.ParentURL, "/")+1:],
					"webUrl": e.ParentURL, "workItemType": map[string]string{"name": "Epic"}}
			}
			nodes = append(nodes, map[string]any{"id": "gid://gitlab/WorkItem/e" + strconv.FormatInt(e.IID, 10),
				"iid": strconv.FormatInt(e.IID, 10), "webUrl": e.WebURL, "title": e.Title, "state": state, "updatedAt": e.Updated,
				"widgets": []any{
					map[string]any{"type": "DESCRIPTION", "description": "epic body"},
					map[string]any{"type": "LABELS", "labels": map[string]any{"nodes": lbls}},
					hierarchy,
				}})
		}
		return out(map[string]any{"data": map[string]any{"group": map[string]any{"workItems": map[string]any{"nodes": nodes}}}})
	case strings.Contains(req.Query, "RigEpicSearch"):
		nodes := []any{}
		want, _ := req.Variables["labels"].([]any)
		for _, e := range append(append([]fakeIssue{}, st.EpicItems...), st.Foreign...) {
			ok := true
			for _, w := range want {
				ok = ok && slices.Contains(e.Labels, fmt.Sprint(w))
			}
			if ok {
				nodes = append(nodes, map[string]any{"iid": strconv.FormatInt(e.IID, 10), "webUrl": e.WebURL, "title": e.Title,
					"workItemType": map[string]string{"name": "Epic"}})
			}
		}
		return out(map[string]any{"data": map[string]any{"group": map[string]any{"workItems": map[string]any{"nodes": nodes}}}})
	case strings.Contains(req.Query, "RigGroupLabels"):
		term := fmt.Sprint(req.Variables["term"])
		nodes := []any{}
		if slices.Contains(st.GroupLabels, term) {
			nodes = append(nodes, map[string]string{"id": "gid://gitlab/GroupLabel/" + term, "title": term})
		}
		return out(map[string]any{"data": map[string]any{"group": map[string]any{"labels": map[string]any{"nodes": nodes}}}})
	case strings.Contains(req.Query, "RigNote"):
		in, _ := req.Variables["input"].(map[string]any)
		if !strings.HasPrefix(fmt.Sprint(in["noteableId"]), "gid://gitlab/WorkItem/e") {
			fmt.Fprintln(os.Stderr, "fake glab: note on a non-epic")
			return 1
		}
		st.Counter++
		saveFake(st)
		return out(map[string]any{"data": map[string]any{"createNote": map[string]any{
			"note": map[string]string{"id": "gid://gitlab/Note/" + strconv.Itoa(500+st.Counter)}, "errors": []string{}}}})
	case strings.Contains(req.Query, "RigState"):
		in, _ := req.Variables["input"].(map[string]any)
		id, _ := strconv.ParseInt(strings.TrimPrefix(fmt.Sprint(in["id"]), "gid://gitlab/WorkItem/e"), 10, 64)
		for i := range st.EpicItems {
			if st.EpicItems[i].IID == id {
				st.Counter++
				st.EpicItems[i].Updated = "2026-01-01T00:00:" + fmt.Sprintf("%02d", st.Counter) + "Z"
				st.EpicItems[i].State = map[string]string{"CLOSE": "closed", "REOPEN": "opened"}[fmt.Sprint(in["stateEvent"])]
			}
		}
		saveFake(st)
		return out(map[string]any{"data": map[string]any{"workItemUpdate": map[string]any{"workItem": map[string]string{"id": fmt.Sprint(in["id"])}, "errors": []string{}}}})
	case strings.Contains(req.Query, "RigParent"):
		nodes := []any{}
		for _, is := range st.Issues {
			if strconv.FormatInt(is.IID, 10) == fmt.Sprint(req.Variables["iid"]) {
				nodes = append(nodes, map[string]string{"id": "gid://gitlab/WorkItem/" + strconv.FormatInt(is.IID, 10)})
			}
		}
		return out(map[string]any{"data": map[string]any{"project": map[string]any{"workItems": map[string]any{"nodes": nodes}}}})
	case strings.Contains(req.Query, "RigLabels"):
		term := fmt.Sprint(req.Variables["term"])
		nodes := []any{}
		if slices.Contains(st.Labels, term) {
			nodes = append(nodes, map[string]string{"id": "gid://gitlab/Label/" + term, "title": term})
		}
		return out(map[string]any{"data": map[string]any{"project": map[string]any{"labels": map[string]any{"nodes": nodes}}}})
	case strings.Contains(req.Query, "RigCreate"):
		in, _ := req.Variables["input"].(map[string]any)
		if in["workItemTypeId"] == "gid://gitlab/WorkItems::Type/8" {
			// A group epic is written to the group, never to the project.
			if in["namespacePath"] != fakeGroup {
				fmt.Fprintln(os.Stderr, "fake glab: epic create outside the group")
				return 1
			}
			st.Counter++
			e := fakeIssue{IID: int64(len(st.EpicItems) + 1), State: "opened", IssueType: "epic",
				Updated: "2026-01-01T00:00:" + fmt.Sprintf("%02d", st.Counter) + "Z"}
			e.Title, _ = in["title"].(string)
			e.WebURL = epicURL(e.IID)
			if lw, ok := in["labelsWidget"].(map[string]any); ok {
				for _, id := range lw["labelIds"].([]any) {
					e.Labels = append(e.Labels, strings.TrimPrefix(fmt.Sprint(id), "gid://gitlab/GroupLabel/"))
				}
			}
			st.EpicItems = append(st.EpicItems, e)
			b, _ := json.Marshal(st)
			_ = os.WriteFile(filepath.Join(os.Getenv("RIG_FAKE_GLAB_DIR"), "state.json"), b, 0o644)
			return out(map[string]any{"data": map[string]any{"workItemCreate": map[string]any{
				"workItem": map[string]any{"iid": strconv.FormatInt(e.IID, 10), "webUrl": e.WebURL, "updatedAt": "2000-01-01T00:00:00Z"}, "errors": []string{}}}})
		}
		st.Counter++
		is := fakeIssue{IID: int64(100 + st.Counter), State: "opened", IssueType: "issue",
			Updated: "2026-01-01T00:00:" + fmt.Sprintf("%02d", st.Counter) + ".123Z"}
		is.Title, _ = in["title"].(string)
		is.WebURL = issueURL(is.IID)
		if lw, ok := in["labelsWidget"].(map[string]any); ok {
			for _, id := range lw["labelIds"].([]any) {
				is.Labels = append(is.Labels, strings.TrimPrefix(fmt.Sprint(id), "gid://gitlab/Label/"))
			}
		}
		if hw, ok := in["hierarchyWidget"].(map[string]any); ok {
			pid := strings.TrimPrefix(fmt.Sprint(hw["parentId"]), "gid://gitlab/WorkItem/")
			if e, isEpic := strings.CutPrefix(pid, "e"); isEpic {
				is.ParentEpic, _ = strconv.ParseInt(e, 10, 64)
			} else {
				is.Parent, _ = strconv.ParseInt(pid, 10, 64)
			}
		}
		st.Issues = append(st.Issues, is)
		b, _ := json.Marshal(st)
		_ = os.WriteFile(filepath.Join(os.Getenv("RIG_FAKE_GLAB_DIR"), "state.json"), b, 0o644)
		return out(map[string]any{"data": map[string]any{"workItemCreate": map[string]any{
			"workItem": map[string]any{"iid": strconv.FormatInt(is.IID, 10), "webUrl": is.WebURL, "updatedAt": strings.Replace(is.Updated, ".123", "", 1)}, "errors": []string{}}}})
	}
	if strings.Contains(req.Query, "workItemTypes") {
		if !st.Hierarchy {
			return out(map[string]any{"data": map[string]any{"project": map[string]any{"workItemTypes": map[string]any{"nodes": []any{
				map[string]any{"name": "Issue", "widgetDefinitions": []any{map[string]string{"type": "LABELS"}}},
			}}}}})
		}
		return out(map[string]any{"data": map[string]any{"project": map[string]any{"workItemTypes": map[string]any{"nodes": []any{
			map[string]any{"name": "Issue", "widgetDefinitions": []any{map[string]string{"type": "HIERARCHY"}}},
		}}}}})
	}
	iid, _ := strconv.ParseInt(fmt.Sprint(req.Variables["iid"]), 10, 64)
	ref := func(is fakeIssue) map[string]any {
		return map[string]any{"iid": strconv.FormatInt(is.IID, 10), "webUrl": is.WebURL, "title": is.Title,
			"workItemType": map[string]string{"name": "Issue"}}
	}
	var nodes []any
	for _, is := range st.Issues {
		if is.IID != iid {
			continue
		}
		var widget = map[string]any{"type": "HIERARCHY", "children": map[string]any{"nodes": []any{}}}
		kids := []any{}
		for _, k := range st.Issues {
			if k.Parent == iid {
				kids = append(kids, ref(k))
			}
		}
		widget["children"] = map[string]any{"nodes": kids}
		for _, e := range st.EpicItems {
			if e.IID == is.ParentEpic {
				widget["parent"] = map[string]any{"iid": strconv.FormatInt(e.IID, 10), "webUrl": e.WebURL, "title": e.Title,
					"workItemType": map[string]string{"name": "Epic"}}
			}
		}
		if is.Parent != 0 {
			for _, p := range st.Issues {
				if p.IID == is.Parent {
					widget["parent"] = ref(p)
				}
			}
		}
		nodes = append(nodes, map[string]any{"widgets": []any{map[string]string{"type": "LABELS"}, widget}})
	}
	if nodes == nil {
		nodes = []any{}
	}
	return out(map[string]any{"data": map[string]any{"project": map[string]any{"workItems": map[string]any{"nodes": nodes}}}})
}

// fakeEnv installs the fake glab on PATH and returns its state dir.
func fakeEnv(t *testing.T, hierarchy bool) string {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	shim := "#!/bin/sh\nRIG_FAKE_GLAB_DIR='" + dir + "' exec '" + exe + "' -test.run='^TestFakeGlab$' -- \"$@\"\n"
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "glab"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	mk := func(iid, parent int64, title string, labels ...string) fakeIssue {
		return fakeIssue{IID: iid, WebURL: issueURL(iid), Title: title, State: "opened", Labels: labels,
			IssueType: "issue", Updated: "2026-01-01T00:00:00Z", Parent: parent}
	}
	st := fakeState{Hierarchy: hierarchy, Group: true, Labels: []string{"rig", "other"}, Issues: []fakeIssue{mk(1, 0, "parent", "rig"), mk(2, 1, "child", "rig"), mk(3, 0, "other", "other")}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readCalls(t *testing.T, dir string) []fakeCall {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(dir, "calls"))
	var calls []fakeCall
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		var c fakeCall
		if err := json.Unmarshal([]byte(l), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}

func saveFake(st *fakeState) {
	b, _ := json.Marshal(st)
	_ = os.WriteFile(filepath.Join(os.Getenv("RIG_FAKE_GLAB_DIR"), "state.json"), b, 0o644)
}
