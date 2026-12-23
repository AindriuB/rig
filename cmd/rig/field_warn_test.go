package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/tracker/trackertest"
	"github.com/AindriuB/rig/internal/workflow"
)

const commaValue = "src/**,docs/**"

func commaWorkflow(t *testing.T) string {
	t.Helper()
	wf := `{
  "name": "cw", "version": 1, "initial": "open",
  "states": { "open": { "action": "start" }, "done": { "final": true } },
  "transitions": [ { "from": "open", "to": "done" } ],
  "fields": {
    "files": { "type": "paths" },
    "more":  { "type": "paths" },
    "tags":  { "type": "list" },
    "deps":  { "type": "tasks" }
  },
  "findings": { "severities": ["P1"], "fields": { "at": { "type": "paths" }, "repro": { "type": "list" } } }
}`
	path := filepath.Join(t.TempDir(), "cw.json")
	if err := os.WriteFile(path, []byte(wf), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// commaEnv is a taskEnv with the paths fields above and some tracked files.
func commaEnv(t *testing.T) *taskEnv {
	t.Helper()
	e := newTaskEnv(t)
	e.env["RIG_WORKFLOW"] = commaWorkflow(t)
	for _, name := range []string{"src/a/x.go", "src/b/y.go", "data/a,b.csv", "cmd/task.go"} {
		p := filepath.Join(e.repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitc(t, e.repo, "add", ".")
	return e
}

// commaLine is the warning of a command that takes --field values.
func commaLine(cmd, field, quoted string) string {
	return "rig " + cmd + ": warning: field " + field + ": " + quoted +
		" is one item, commas included; for several, repeat --field or pass a JSON array\n"
}

func wantStderr(t *testing.T, r result, want string) {
	t.Helper()
	if r.code != 0 || r.errOut != want {
		t.Errorf("exit %d, stderr %q, want 0 and %q", r.code, r.errOut, want)
	}
}

func TestTaskNewCommaWarning(t *testing.T) {
	e := commaEnv(t)
	r := e.rig("task", "new", "--slug", "n", "--title", "N", "--field", "files="+commaValue, "--json")
	wantStderr(t, r, commaLine("task new", "files", `"src/**,docs/**"`))
	wantFields(t, decodeObj(t, r.out)["fields"], `{"files":["src/**,docs/**"]}`)
}

func TestTaskSetCommaWarning(t *testing.T) {
	e := commaEnv(t)
	e.newTask("s")
	// The second run sets the value already stored, and warns again.
	for _, extra := range [][]string{{"--json"}, nil} {
		r := e.rig(append([]string{"task", "set", "s", "--field", "files=" + commaValue}, extra...)...)
		wantStderr(t, r, commaLine("task set", "files", `"src/**,docs/**"`))
		if extra != nil {
			wantFields(t, decodeObj(t, r.out)["fields"], `{"files":["src/**,docs/**"]}`)
		}
	}
}

func TestTaskNewFromCommaWarning(t *testing.T) {
	e := newTrkEnv(t, ghCfg())
	e.envVars["RIG_WORKFLOW"] = commaWorkflow(t)
	e.tr = trackertest.New(allCaps, []tracker.Issue{issue("12", "Fix it")}, nil)
	for _, want := range []string{commaLine("task new", "files", `"src/**,docs/**"`), ""} {
		e.err.Reset()
		e.out.Reset()
		var v workflow.TaskView
		code := e.json(&v, "task", "new", "--from", "12", "--field", "files="+commaValue)
		if got := e.err.String(); code != 0 || strings.Count(got, "commas included") != strings.Count(want, "commas included") || !strings.Contains(got, want) {
			t.Errorf("exit %d, stderr %q, want %q", code, got, want)
		}
	}
}

func TestFindingAddCommaWarning(t *testing.T) {
	e := commaEnv(t)
	e.newTask("f")
	add := []string{"finding", "add", "f", "--severity", "P1", "--summary", "x", "--field", "at=" + commaValue, "--json"}
	r := e.rig(add...)
	wantStderr(t, r, commaLine("finding add", "at", `"src/**,docs/**"`))
	wantFields(t, decodeObj(t, r.out)["finding"].(map[string]any)["fields"], `{"at":["src/**,docs/**"]}`)
	r = e.rig(add...)
	wantStderr(t, r, "")
	if decodeObj(t, r.out)["duplicate"] != true {
		t.Errorf("not a duplicate: %s", r.out)
	}
}

func TestTaskEditCommaWarning(t *testing.T) {
	e := commaEnv(t)
	e.newTask("ed", "--field", "files="+commaValue)
	edit := func(sections string) result {
		return e.editWith(t, map[string]string{"RIG_EDIT_WRITE": "# Title ed\n" + sections}, "ed")
	}
	// Left alone, while another section changes.
	wantStderr(t, edit("\n## files\n\nsrc/**,docs/**\n\n## tags\n\nt\n"), "")
	// Other text, same value as stored.
	wantStderr(t, edit("\n## files\n\n  src/**,docs/**  \n"), "")
	r := edit("\n## more\n\nb,c\n\n## files\n\na,b\n")
	wantStderr(t, r, `rig task edit: warning: field files: "a,b" is one item, commas included; for several, write a JSON array`+"\n"+
		`rig task edit: warning: field more: "b,c" is one item, commas included; for several, write a JSON array`+"\n")
	wantFields(t, decodeObj(t, r.out)["fields"], `{"files":["a,b"],"more":["b,c"],"tags":["t"]}`)
	wantStderr(t, edit("\n## files\n\n[\"c,d\"]\n"), "")
}

func TestTaskEditLinesCommaWarning(t *testing.T) {
	e := commaEnv(t)
	e.newTask("ed")
	edit := func(sections string) result {
		return e.editWith(t, map[string]string{"RIG_EDIT_WRITE": "# Title ed\n" + sections}, "ed")
	}
	line := func(quoted string) string {
		return "rig task edit: warning: field files: " + quoted + " is one item, line breaks included; for several, write a JSON array\n"
	}
	r := edit("\n## files\n\nsrc/**\ndocs/**\n")
	wantStderr(t, r, line(`"src/**\ndocs/**"`))
	wantFields(t, decodeObj(t, r.out)["fields"], `{"files":["src/**\ndocs/**"]}`)
	wantStderr(t, edit("\n## files\n\na,b\n\nc\n"), line(`"a,b\n\nc"`))
	wantStderr(t, edit("\n## files\n\n\n\n  one  \n\n\n"), "")
	wantStderr(t, edit("\n## files\n\n[\n  \"a,b\",\n  \"c\"\n]\n"), "")
	wantStderr(t, edit("\n## tags\n\nx,\ny\n"), "")
	wantStderr(t, e.rig("task", "set", "ed", "--field", "files=p\nq"), "")
}

func TestCommaWarningTrackedFile(t *testing.T) {
	e := commaEnv(t)
	e.newTask("m")
	for _, from := range []string{e.repo, filepath.Join(e.repo, "src", "a")} {
		e.repo = from
		for _, v := range []string{"data/a,b.csv", "data/*,*.csv", "cmd/[t,f]*sk.go"} {
			wantStderr(t, e.rig("task", "set", "m", "--field", "files="+v), "")
		}
		wantStderr(t, e.rig("task", "set", "m", "--field", "files=x,y"), commaLine("task set", "files", `"x,y"`))
	}
}

func TestCommaWarningNone(t *testing.T) {
	e := commaEnv(t)
	e.newTask("o")
	e.newTask("p")
	wantStderr(t, e.rig("task", "set", "o", "--field", `files=["a,b"]`, "--field", "tags=a,b", "--field", "deps=o,p"), "")

	// Refused: the field changes between the read and the write.
	e.before = func() { e.setUnderneath("o", "files", []string{"z"}) }
	r := e.rig("task", "set", "o", "--field", "files="+commaValue)
	if r.code != 1 || strings.Contains(r.errOut, "warning") {
		t.Errorf("refused set: %+v", r)
	}
	for _, args := range [][]string{
		{"task", "new", "--slug", "o", "--title", "again", "--field", "files=" + commaValue},
		{"finding", "add", "o", "--severity", "P9", "--summary", "x", "--field", "at=" + commaValue},
	} {
		if r := e.rig(args...); r.code == 0 || strings.Contains(r.errOut, "warning") {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

// git has no {a,b}, so the pattern matches nothing though each half would.
func TestCommaWarningBraces(t *testing.T) {
	e := commaEnv(t)
	e.newTask("b")
	wantStderr(t, e.rig("task", "set", "b", "--field", "files=src/{a,b}/**"), commaLine("task set", "files", `"src/{a,b}/**"`))
}

func TestCommaWarningTwoValues(t *testing.T) {
	e := commaEnv(t)
	e.newTask("t")
	wantStderr(t, e.rig("task", "set", "t", "--field", "files=c,d", "--field", "files=a,b"),
		commaLine("task set", "files", `"c,d"`)+commaLine("task set", "files", `"a,b"`))
	wantStderr(t, e.rig("task", "set", "t", "--field", "files=plain", "--field", "files=a,b"),
		commaLine("task set", "files", `"a,b"`))
}

func TestCommaWarningNoGitList(t *testing.T) {
	e := commaEnv(t)
	e.newTask("g")
	if err := os.WriteFile(filepath.Join(e.repo, ".git", "index"), []byte("not an index"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := e.rig("task", "set", "g", "--field", "files=data/a,b.csv", "--json")
	wantStderr(t, r, commaLine("task set", "files", `"data/a,b.csv"`))
	wantFields(t, decodeObj(t, r.out)["fields"], `{"files":["data/a,b.csv"]}`)
}
