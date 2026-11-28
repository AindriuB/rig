// Package task holds the task operations behind the rig task commands: field
// parsing and change detection, the edit-file format, worktree start and
// finish decisions, and link helpers. It takes a store, a workflow or a repo
// as parameters and prints nothing.
package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

// FieldType returns the type of the task field name, which may also be
// "title" or "body" when meta is set.
func FieldType(wf *workflow.Workflow, name string, meta bool) (workflow.Field, bool) {
	if meta && (name == "title" || name == "body") {
		return workflow.Field{Type: workflow.TypeText}, true
	}
	f, ok := wf.Fields[name]
	return f, ok
}

// ParseFieldArgs reads `name=value` arguments against the workflow's fields.
// A list field may repeat, its items joining; any other field may not. With
// meta, "title" and "body" are fields too.
func ParseFieldArgs(wf *workflow.Workflow, raw []string, meta bool) (map[string]any, error) {
	out := map[string]any{}
	for _, kv := range raw {
		name, val, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("--field %q: want name=value", kv)
		}
		f, ok := FieldType(wf, name, meta)
		if !ok {
			return nil, fmt.Errorf("unknown field %q", name)
		}
		v, err := workflow.ParseFieldValue(f, val)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", name, err)
		}
		if prev, dup := out[name]; dup {
			p, pok := prev.([]string)
			n, nok := v.([]string)
			if !pok || !nok {
				return nil, fmt.Errorf("field %s given more than once", name)
			}
			v = append(append([]string{}, p...), n...)
		}
		out[name] = v
	}
	if t, ok := out["title"].(string); ok && strings.TrimSpace(t) == "" {
		return nil, errors.New("title must not be empty")
	}
	return out, nil
}

// FieldEvents returns one field event per name in changes, in name order.
func FieldEvents(changes map[string]any) ([]store.Event, error) {
	var evs []store.Event
	for _, n := range sortedNames(changes) {
		ev, err := store.NewEvent(store.KindField, store.FieldData{Name: n, Value: changes[n]})
		if err != nil {
			return nil, err
		}
		evs = append(evs, ev)
	}
	return evs, nil
}

// ChangedFields returns the entries of vals that differ from t's own value.
func ChangedFields(t store.Task, vals map[string]any) map[string]any {
	changed := map[string]any{}
	for n, v := range vals {
		if !SameValue(CurrentValue(t, n), v) {
			changed[n] = v
		}
	}
	return changed
}

// CurrentValue is the task's value for a field name, or nil when unset.
func CurrentValue(t store.Task, name string) any {
	switch name {
	case "title":
		return t.Title
	case "body":
		return t.Body
	}
	return t.Fields[name]
}

// SameValue compares two field values by their JSON form, after the types
// the command parses and the types a store reads back are made alike.
func SameValue(a, b any) bool {
	return canonical(a) == canonical(b)
}

func canonical(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case []any:
		s := make([]string, len(x))
		for i, e := range x {
			s[i], _ = e.(string)
		}
		v = s
	case float64:
		if x == float64(int(x)) {
			v = int(x)
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

// Refuse makes the error for a refused change: the command layer returns its
// own refusal type, so the exit code stays 1.
type Refuse func(reason string) error

// UpdateFields writes one field event per changed value and returns the task
// after. With nothing changed it writes nothing.
func UpdateFields(ctx context.Context, st store.Store, refuse Refuse, t store.Task, changed map[string]any) (store.Task, error) {
	if len(changed) == 0 {
		return t, nil
	}
	if err := OwnedRefusal(refuse, t, changed); err != nil {
		return store.Task{}, err
	}
	evs, err := FieldEvents(changed)
	if err != nil {
		return store.Task{}, err
	}
	return st.Update(ctx, t.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		// Again on the task as it is now: a link may have landed since t was read.
		if err := OwnedRefusal(refuse, cur, changed); err != nil {
			return nil, err
		}
		var moved []string
		for _, n := range sortedNames(changed) {
			if !SameValue(CurrentValue(cur, n), CurrentValue(t, n)) {
				moved = append(moved, n)
			}
		}
		if len(moved) > 0 {
			return nil, refuse("changed since it was read: " + strings.Join(moved, ", "))
		}
		return evs, nil
	})
}

func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
