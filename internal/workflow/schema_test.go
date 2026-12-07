package workflow

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const schemaID = "https://raw.githubusercontent.com/AindriuB/rig/main/schema/workflow.schema.json"

func loadSchema(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "schema", "workflow.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	return s
}

// resolve follows a local "$ref" ("#/$defs/name").
func resolve(root, node map[string]any) map[string]any {
	ref, ok := node["$ref"].(string)
	if !ok {
		return node
	}
	cur := root
	for _, p := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		cur = cur[p].(map[string]any)
	}
	return cur
}

func TestSchemaIdentity(t *testing.T) {
	s := loadSchema(t)
	if s["$schema"] != "https://json-schema.org/draft/2020-12/schema" || s["$id"] != schemaID {
		t.Errorf("$schema/$id = %v / %v", s["$schema"], s["$id"])
	}
}

func jsonKeys(t reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		keys[name] = true
	}
	return keys
}

func sortedSet(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// compareKeys fails naming each key present on one side only.
func compareKeys(t *testing.T, where string, want map[string]bool, props map[string]any) {
	t.Helper()
	for _, k := range sortedSet(want) {
		if _, ok := props[k]; !ok {
			t.Errorf("%s: JSON key %q has no schema property", where, k)
		}
	}
	for k := range props {
		if !want[k] {
			t.Errorf("%s: schema property %q has no JSON key", where, k)
		}
	}
}

// walkType compares a Go type with its schema node, then descends.
func walkType(t *testing.T, root map[string]any, where string, typ reflect.Type, node map[string]any) {
	t.Helper()
	node = resolve(root, node)
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch {
	case typ == reflect.TypeOf(StateList{}), typ == reflect.TypeOf(Gate{}), typ == reflect.TypeOf(EvalActor{}):
		return // string-or-list, gates and actors are checked on their own
	case typ.Kind() == reflect.Struct:
		props, _ := node["properties"].(map[string]any)
		compareKeys(t, where, jsonKeys(typ), props)
		for i := range typ.NumField() {
			f := typ.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if p, ok := props[name].(map[string]any); ok && f.IsExported() {
				walkType(t, root, where+"."+name, f.Type, p)
			}
		}
	case typ.Kind() == reflect.Map && typ.Key().Kind() == reflect.String:
		if ap, ok := node["additionalProperties"].(map[string]any); ok {
			walkType(t, root, where+".*", typ.Elem(), ap)
		} else {
			t.Errorf("%s: a map needs a schema for its values", where)
		}
	case typ.Kind() == reflect.Slice:
		if it, ok := node["items"].(map[string]any); ok {
			walkType(t, root, where+"[]", typ.Elem(), it)
		} else {
			t.Errorf("%s: a slice needs a schema for its items", where)
		}
	}
}

func TestSchemaKeysMatchGoTypes(t *testing.T) {
	root := loadSchema(t)
	walkType(t, root, "workflow", reflect.TypeOf(Workflow{}), root)

	// Gate kinds and their argument keys (the arguments are local types in
	// Gate.UnmarshalJSON, so they are listed here).
	args := map[string][]string{
		GateNoOpenFindings: {"severity"},
		GateCounterBelow:   {"counter", "max"},
	}
	gate := resolve(root, root["$defs"].(map[string]any)["gate"].(map[string]any))
	kinds := map[string]bool{}
	for _, k := range gateKinds {
		kinds[k] = true
	}
	seen := map[string]bool{}
	for _, b := range gate["oneOf"].([]any) {
		props := b.(map[string]any)["properties"].(map[string]any)
		for kind, p := range props {
			seen[kind] = true
			if want, ok := args[kind]; ok {
				got := resolve(root, p.(map[string]any))["properties"].(map[string]any)
				m := map[string]bool{}
				for _, a := range want {
					m[a] = true
				}
				compareKeys(t, "gate "+kind, m, got)
			}
		}
	}
	compareKeys(t, "gate kinds", kinds, func() map[string]any {
		m := map[string]any{}
		for k := range seen {
			m[k] = true
		}
		return m
	}())
}

// check validates v against node, returning the first violation.
func check(root, node map[string]any, v any, path string) error {
	node = resolve(root, node)
	if ty, ok := node["type"].(string); ok {
		ok := false
		switch ty {
		case "object":
			_, ok = v.(map[string]any)
		case "array":
			_, ok = v.([]any)
		case "string":
			_, ok = v.(string)
		case "boolean":
			_, ok = v.(bool)
		case "integer":
			f, isNum := v.(float64)
			ok = isNum && f == float64(int64(f))
		}
		if !ok {
			return fmt.Errorf("%s: want %s", path, ty)
		}
	}
	if en, ok := node["enum"].([]any); ok && !slices.Contains(en, v) {
		return fmt.Errorf("%s: %v is not one of %v", path, v, en)
	}
	if lo, ok := node["minimum"].(float64); ok {
		if f, isNum := v.(float64); isNum && f < lo {
			return fmt.Errorf("%s: %v is below %v", path, f, lo)
		}
	}
	if pat, ok := node["pattern"].(string); ok {
		if s, isStr := v.(string); isStr && !strings.Contains(s, pat) {
			return fmt.Errorf("%s: does not match %s", path, pat)
		}
	}
	if obj, ok := v.(map[string]any); ok {
		if n, ok := node["minProperties"].(float64); ok && float64(len(obj)) < n {
			return fmt.Errorf("%s: too few properties", path)
		}
		if n, ok := node["maxProperties"].(float64); ok && float64(len(obj)) > n {
			return fmt.Errorf("%s: too many properties", path)
		}
		if req, ok := node["required"].([]any); ok {
			for _, r := range req {
				if _, has := obj[r.(string)]; !has {
					return fmt.Errorf("%s: missing %q", path, r)
				}
			}
		}
		props, hasProps := node["properties"].(map[string]any)
		_, hasAP := node["additionalProperties"]
		if !hasProps && !hasAP {
			obj = nil // a node that only has oneOf constrains through its alternatives
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sub, known := props[k].(map[string]any)
			if !known {
				switch ap := node["additionalProperties"].(type) {
				case map[string]any:
					sub = ap
				default:
					return fmt.Errorf("%s: unknown key %q", path, k)
				}
			}
			if err := check(root, sub, obj[k], path+"."+k); err != nil {
				return err
			}
		}
	}
	if arr, ok := v.([]any); ok {
		if it, ok := node["items"].(map[string]any); ok {
			for i, e := range arr {
				if err := check(root, it, e, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	if alts, ok := node["oneOf"].([]any); ok {
		n := 0
		for _, a := range alts {
			if check(root, a.(map[string]any), v, path) == nil {
				n++
			}
		}
		if n != 1 {
			return fmt.Errorf("%s: matches %d of the oneOf alternatives, want 1", path, n)
		}
	}
	return nil
}

func schemaCorpus(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, n := range Presets() {
		data, err := presets.ReadFile("presets/" + n + ".json")
		if err != nil {
			t.Fatal(err)
		}
		out["preset "+n] = data
	}
	for _, n := range Templates() {
		data, _ := Template(n)
		out["template "+n] = data
	}
	data, err := os.ReadFile(filepath.Join("testdata", "review-loop.json"))
	if err != nil {
		t.Fatal(err)
	}
	out["review-loop.json"] = data
	return out
}

func decodeAny(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSchemaAcceptsShippedWorkflows(t *testing.T) {
	root := loadSchema(t)
	for name, data := range schemaCorpus(t) {
		if err := check(root, root, decodeAny(t, data), "$"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSchemaRejectsBadWorkflows(t *testing.T) {
	root := loadSchema(t)
	data, _ := Template("kit-loop")
	unknownKey := decodeAny(t, data)
	unknownKey["bogus"] = 1
	unknownGate := decodeAny(t, data)
	tr := unknownGate["transitions"].([]any)[0].(map[string]any)
	tr["gates"] = []any{map[string]any{"noSuchGate": true}}
	for name, v := range map[string]map[string]any{"unknown key": unknownKey, "unknown gate kind": unknownGate} {
		if err := check(root, root, v, "$"); err == nil {
			t.Errorf("%s: the checker accepted it", name)
		}
	}
}

func TestSchemaKeyLoads(t *testing.T) {
	data, _ := Template("minimal")
	v := decodeAny(t, data)
	v["$schema"] = schemaID
	withKey, _ := json.Marshal(v)
	w, err := Parse(withKey)
	if err != nil {
		t.Fatal(err)
	}
	if w.Schema != schemaID {
		t.Errorf("Schema = %q", w.Schema)
	}
	if probs := w.Validate(); len(probs) != 0 {
		t.Errorf("Validate: %v", probs)
	}
	delete(v, "$schema")
	v["$schemaa"] = schemaID
	typo, _ := json.Marshal(v)
	if _, err := Parse(typo); err == nil {
		t.Error("$schemaa parsed")
	}
}

// TestSchemaRequiredIsReported drops each required key from every shipped
// file that declares it, in each oneOf branch that file matches, and wants
// Validate or Parse to complain, so the schema never refuses a file that loads.
func TestSchemaRequiredIsReported(t *testing.T) {
	root := loadSchema(t)
	for name, data := range schemaCorpus(t) {
		var walk func(node map[string]any, v any, path string)
		walk = func(node map[string]any, v any, path string) {
			node = resolve(root, node)
			if branches, ok := node["oneOf"].([]any); ok {
				for _, b := range branches {
					bm := b.(map[string]any)
					if check(root, bm, v, "$") == nil {
						walk(bm, v, path)
					}
				}
				return
			}
			switch x := v.(type) {
			case map[string]any:
				req, _ := node["required"].([]any)
				props, _ := node["properties"].(map[string]any)
				for _, r := range req {
					k := r.(string)
					doc := decodeAny(t, data)
					if !deleteAt(doc, path, k) {
						continue
					}
					b, _ := json.Marshal(doc)
					w, err := Parse(b)
					if err == nil && len(w.Validate()) == 0 {
						t.Errorf("%s %s: dropping required %q is not reported", name, path, k)
					}
				}
				for k, e := range x {
					sub, ok := props[k].(map[string]any)
					if !ok {
						sub, _ = node["additionalProperties"].(map[string]any)
					}
					if sub != nil {
						walk(sub, e, path+"/"+k)
					}
				}
			case []any:
				if it, ok := node["items"].(map[string]any); ok {
					for i, e := range x {
						walk(it, e, path+"/"+strconv.Itoa(i))
					}
				}
			}
		}
		walk(root, decodeAny(t, data), "")
	}
}

// deleteAt removes key k from the object at the slash path in doc.
func deleteAt(doc map[string]any, path, k string) bool {
	var cur any = doc
	for _, p := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if p == "" {
			continue
		}
		switch c := cur.(type) {
		case map[string]any:
			cur = c[p]
		case []any:
			i, _ := strconv.Atoi(p)
			cur = c[i]
		}
	}
	m, ok := cur.(map[string]any)
	if ok {
		delete(m, k)
	}
	return ok
}
