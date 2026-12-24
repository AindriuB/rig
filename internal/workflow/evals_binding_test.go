package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/store"
)

func bindingFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "cmd", "rig", "testdata", "eval-binding.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func bindingWorkflow(t *testing.T) *Workflow {
	t.Helper()
	w, err := Parse(bindingFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestEvalBindingFaults(t *testing.T) {
	both := map[string]string{"AC1": "pass", "AC2": "pass"}
	ids := []any{"AC1", "AC2"}
	cases := []struct {
		name            string
		spec, required  any // the task's fields; nil is no value
		recorded        string
		criteria        map[string]string
		verdict         string
		reason, details string
		criteriaRule    bool // the stage also sets criteria: true
	}{
		{name: "pass", spec: "A", required: []string{"AC2", "AC1"}, recorded: "A", criteria: both},
		{name: "differs", spec: "B", required: ids, recorded: "A", criteria: both,
			reason:  `recorded spec "A" is not field specRev "B"`,
			details: `{"spec":{"field":"specRev","expected":"B","recorded":"A"}}`},
		{name: "no trimming", spec: "A ", required: ids, recorded: "A", criteria: both,
			reason:  `recorded spec "A" is not field specRev "A "`,
			details: `{"spec":{"field":"specRev","expected":"A ","recorded":"A"}}`},
		{name: "no case folding", spec: "a", required: ids, recorded: "A", criteria: both,
			reason:  `recorded spec "A" is not field specRev "a"`,
			details: `{"spec":{"field":"specRev","expected":"a","recorded":"A"}}`},
		{name: "none recorded", spec: "A", required: ids, criteria: both,
			reason: "no spec recorded", details: `{"spec":{"field":"specRev","expected":"A"}}`},
		{name: "blank recorded", spec: "A", required: ids, recorded: " \t", criteria: both,
			reason: "no spec recorded", details: `{"spec":{"field":"specRev","expected":"A"}}`},
		{name: "spec unset", required: ids, recorded: "A", criteria: both,
			reason:  "field specRev is not set",
			details: `{"spec":{"field":"specRev","recorded":"A","fieldFault":"unset"}}`},
		{name: "spec blank", spec: "  ", required: ids, recorded: "A", criteria: both,
			reason:  "field specRev is not set",
			details: `{"spec":{"field":"specRev","recorded":"A","fieldFault":"unset"}}`},
		{name: "both sides missing", required: ids, criteria: both,
			reason:  "no spec recorded, field specRev is not set",
			details: `{"spec":{"field":"specRev","fieldFault":"unset"}}`},
		{name: "spec type", spec: 7.0, required: ids, recorded: "A", criteria: both,
			reason:  "field specRev is not a string",
			details: `{"spec":{"field":"specRev","recorded":"A","fieldFault":"type"}}`},
		{name: "list unset", spec: "A", recorded: "A", criteria: both,
			reason:  "field requiredCriteria is not set",
			details: `{"criteria":{"field":"requiredCriteria","fieldFault":"unset"}}`},
		{name: "list empty", spec: "A", required: []any{}, recorded: "A", criteria: both,
			reason:  "field requiredCriteria is not set",
			details: `{"criteria":{"field":"requiredCriteria","fieldFault":"unset"}}`},
		{name: "list type", spec: "A", required: "AC1", recorded: "A", criteria: both,
			reason:  "field requiredCriteria is not a list of strings",
			details: `{"criteria":{"field":"requiredCriteria","fieldFault":"type"}}`},
		{name: "item type, failed still told", spec: "A", required: []any{"AC1", 2.0}, recorded: "A",
			criteria: map[string]string{"AC9": "fail"},
			reason:   `field requiredCriteria is not a list of strings, failed criteria "AC9"`,
			details:  `{"criteria":{"field":"requiredCriteria","fieldFault":"type","failed":["AC9"]}}`},
		{name: "none recorded of two", spec: "A", required: ids, recorded: "A",
			reason:  `missing criteria "AC1", "AC2"`,
			details: `{"criteria":{"field":"requiredCriteria","missing":["AC1","AC2"]}}`},
		{name: "blank id only", spec: "A", required: []any{" "}, recorded: "A",
			reason:  "field requiredCriteria has a blank ID",
			details: `{"criteria":{"field":"requiredCriteria","blankRequired":1}}`},
		{name: "repeated id", spec: "A", required: []any{"AC1", "AC2", "AC1", "AC1"}, recorded: "A", criteria: both,
			reason:  `field requiredCriteria repeats "AC1"`,
			details: `{"criteria":{"field":"requiredCriteria","repeatedRequired":["AC1"]}}`},
		{name: "criteriaField replaces criteria rule", criteriaRule: true, spec: "A", required: ids, recorded: "A",
			criteria: map[string]string{"AC1": "pass", "AC2": "fail"},
			reason:   `failed criteria "AC2"`,
			details:  `{"criteria":{"field":"requiredCriteria","failed":["AC2"]}}`},
		{name: "every fault", spec: "B", recorded: "A", verdict: "fail",
			required: []any{"b", "B", "", "b", " "},
			criteria: map[string]string{"z": "pass", "Z": "fail"},
			reason: `verdict fail, recorded spec "A" is not field specRev "B", missing criteria "B", "b", ` +
				`unexpected criteria "Z", "z", failed criteria "Z", ` +
				`field requiredCriteria has a blank ID, field requiredCriteria repeats "b"`,
			details: `{"spec":{"field":"specRev","expected":"B","recorded":"A"},"criteria":{"field":"requiredCriteria",` +
				`"missing":["B","b"],"unexpected":["Z","z"],"failed":["Z"],"blankRequired":2,"repeatedRequired":["b"]}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := bindingWorkflow(t)
			if c.criteriaRule {
				stage := w.Evals["acceptance"]
				stage.Criteria = true
				w.Evals["acceptance"] = stage
			}
			if c.verdict == "" {
				c.verdict = "pass"
			}
			fields := map[string]any{}
			if c.spec != nil {
				fields["specRev"] = c.spec
			}
			if c.required != nil {
				fields["requiredCriteria"] = c.required
			}
			task := store.Task{State: "open", Fields: fields, Evals: []store.Eval{{EvalData: store.EvalData{
				Stage: "acceptance", Verdict: c.verdict, Sha: shaHead, Spec: c.recorded, Criteria: c.criteria}}}}
			r := w.EvalsAt(task, shaHead)[0]
			status := EvalPass
			if c.reason != "" {
				status = EvalFail
			}
			if r.Status != status || r.Reason != c.reason {
				t.Errorf("status %s reason %q, want %s %q", r.Status, r.Reason, status, c.reason)
			}
			got, err := json.Marshal(r.Details)
			if err != nil {
				t.Fatal(err)
			}
			want := c.details
			if want == "" {
				want = "null"
			}
			var g, x any
			if json.Unmarshal(got, &g) != nil || json.Unmarshal([]byte(want), &x) != nil || !reflect.DeepEqual(g, x) {
				t.Errorf("details = %s, want %s", got, want)
			}
			gate := firstResult(t, w, headEnv(shaHead), task, "open", Args{Sha: shaHead})
			if c.reason == "" {
				if !gate.OK {
					t.Errorf("gate = %+v", gate)
				}
				return
			}
			msg := "acceptance: record at head " + shaHead + " fails: " + c.reason
			if gate.Message != msg || len(gate.Evidence) != 1 || !reflect.DeepEqual(gate.Evidence[0].Details, r.Details) {
				t.Errorf("gate = %+v, want %q with the same details", gate, msg)
			}
		})
	}
}

func TestEvalBindingLoad(t *testing.T) {
	// stage returns the fixture with one key of its stage set to v.
	stage := func(t *testing.T, key string, v any) []byte {
		t.Helper()
		doc := decodeAny(t, bindingFixture(t))
		doc["evals"].(map[string]any)["acceptance"].(map[string]any)[key] = v
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	root := loadSchema(t)
	if err := check(root, root, decodeAny(t, bindingFixture(t)), "$"); err != nil {
		t.Errorf("schema refuses the fixture: %v", err)
	}
	for key, other := range map[string]string{"specField": "requiredCriteria", "criteriaField": "specRev"} {
		for name, want := range map[string]string{
			"": "is empty", "nope": "not declared", "title": "built-in", "body": "built-in", other: "is of type",
		} {
			w, err := Parse(stage(t, key, name))
			if err != nil {
				t.Fatal(err)
			}
			ps := w.Validate()
			if len(ps) != 1 || ps[0].Path != "evals.acceptance."+key || !strings.Contains(ps[0].Message, want) {
				t.Errorf("%s %q: problems = %v, want one saying %q", key, name, ps, want)
			}
		}
		// null counts as not given.
		if w, err := Parse(stage(t, key, nil)); err != nil || len(w.Validate()) != 0 {
			t.Errorf("%s null: %v", key, err)
		}
		if check(root, root, decodeAny(t, stage(t, key, 1)), "$") == nil {
			t.Errorf("schema accepts a number for %s", key)
		}
	}
	// Giving criteria as well is allowed.
	if w, err := Parse(stage(t, "criteria", true)); err != nil || len(w.Validate()) != 0 {
		t.Errorf("criteria with criteriaField: %v", err)
	}
}

func TestEvalBindingExplain(t *testing.T) {
	moves := bindingWorkflow(t).Explain().Moves
	want := "needs a passing record at the branch head for acceptance" +
		" (acceptance: spec equal to field specRev, criteria exactly the IDs in field requiredCriteria)"
	for _, m := range moves {
		if len(m.Gates) != 1 || m.Gates[0].Sentence != want || !strings.Contains(m.Sentence, want) {
			t.Errorf("move %+v, want gate %q", m, want)
		}
	}
	plain := "needs a passing record at the branch head for build"
	if got := evalWorkflow(t).Explain().Moves[0].Gates[0].Sentence; got != plain {
		t.Errorf("without the keys: %q, want %q", got, plain)
	}
}
