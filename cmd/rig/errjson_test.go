package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/workflow"
)

// errDoc decodes the one failure document on stdout.
func errDoc(t *testing.T, r result) (body struct {
	Code    string                `json:"code"`
	Message string                `json:"message"`
	Task    string                `json:"task"`
	Gates   []workflow.GateResult `json:"gates"`
	Details map[string]any        `json:"details"`
}) {
	t.Helper()
	var doc struct {
		Error *json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal([]byte(r.out), &doc); err != nil || doc.Error == nil || strings.Count(r.out, "\n") != 1 {
		t.Fatalf("stdout is not one error document: %q (%v)", r.out, err)
	}
	if err := json.Unmarshal(*doc.Error, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

// AC2: a failing command prints one document with its code; AC4: the exit
// code and stderr are the same without --json.
func TestJSONErrorDocument(t *testing.T) {
	e := newTaskEnv(t)
	e.newTask("r")
	e.newTask("same")
	e.newTask("same")
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"name":"bad","version":1,"initial":"nowhere","states":{"a":{}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
		env  string
		code string
		exit int
	}{
		{"unknown-task", []string{"task", "show", "nope"}, "", "unknown-task", 2},
		{"ambiguous-task", []string{"task", "show", "same"}, "", "ambiguous-task", 2},
		{"usage", []string{"task", "show"}, "", "usage", 2},
		{"unknown option", []string{"task", "show", "r", "--bogus"}, "", "usage", 2},
		{"bad pr state", []string{"pr", "list", "--state", "bogus"}, "", "usage", 2},
		{"unknown-finding", []string{"finding", "set", "r", "f-nope", "--status", "fixed"}, "", "unknown-finding", 2},
		{"unknown-task finding set", []string{"finding", "set", "nope", "f-nope", "--status", "fixed"}, "", "unknown-task", 2},
		{"no-transition", []string{"task", "move", "r", "nowhere"}, "", "no-transition", 1},
		{"gate-refused", []string{"task", "move", "r", "done"}, "", "gate-refused", 1},
		{"workflow-invalid", []string{"task", "move", "r", "done"}, bad, "workflow-invalid", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.env != "" {
				defer func(old string) { e.env["RIG_WORKFLOW"] = old }(e.env["RIG_WORKFLOW"])
				e.env["RIG_WORKFLOW"] = c.env
			}
			plain := e.rig(c.args...)
			r := e.rig(append(c.args, "--json")...)
			if r.code != c.exit || plain.code != c.exit || plain.out != "" {
				t.Fatalf("exit %d / %d, plain stdout %q, want exit %d", r.code, plain.code, plain.out, c.exit)
			}
			if !strings.Contains(r.errOut, strings.TrimPrefix(plain.errOut, "rig ")[:8]) {
				t.Errorf("stderr changed: %q vs %q", r.errOut, plain.errOut)
			}
			doc := errDoc(t, r)
			if doc.Code != c.code || doc.Message == "" {
				t.Fatalf("document = %+v, want code %s", doc, c.code)
			}
			if c.code == "gate-refused" {
				if doc.Task != "r" || len(doc.Gates) == 0 || doc.Gates[0].OK || doc.Gates[0].Code != errcode.FieldUnset {
					t.Fatalf("gate refusal = %+v", doc)
				}
			}
			if c.code == "ambiguous-task" && len(doc.Details["matches"].([]any)) != 2 {
				t.Fatalf("details = %v", doc.Details)
			}
		})
	}
}

// AC2: a forge that cannot be reached fails rig pr with forge-unavailable.
func TestJSONErrorForgeUnavailable(t *testing.T) {
	var out, errOut strings.Builder
	a := &app{stdout: &out, stderr: &errOut, cwd: t.TempDir(), getenv: func(string) string { return "" },
		forge: func(context.Context, string) (forge.Forge, error) { return nil, errors.New("no forge here") }}
	if code := a.run(ctx, []string{"pr", "list", "--json"}); code != 2 {
		t.Fatalf("exit %d", code)
	}
	doc := errDoc(t, result{out: out.String()})
	if doc.Code != "forge-unavailable" || doc.Message != "no forge here" {
		t.Fatalf("document = %+v", doc)
	}
}

// AC5: a command with its own JSON documents gets no second one.
func TestJSONErrorOptOut(t *testing.T) {
	for _, args := range [][]string{{"clean", "--bogus"}, {"update", "--bogus"}, {"hooks", "deliver", "--bogus"}, {"tracker", "status", "--bogus"}} {
		r := rig(t, t.TempDir(), nil, nil, append(args, "--json")...)
		var doc struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if r.code == 0 || (json.Unmarshal([]byte(r.out), &doc) == nil && doc.Error.Code != "") {
			t.Errorf("rig %v: exit %d, stdout %q has a coded error document", args, r.code, r.out)
		}
	}
}

// AC9/AC10: --tree with --json is a usage error, not "error".
func TestJSONErrorWorkflowShowTreeJSON(t *testing.T) {
	r := newTaskEnv(t).rig("workflow", "show", "--tree", "--json")
	if r.code != 2 {
		t.Fatalf("exit %d", r.code)
	}
	if doc := errDoc(t, r); doc.Code != "usage" {
		t.Fatalf("document = %+v", doc)
	}
}
