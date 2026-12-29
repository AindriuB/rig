package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// AC6: names one per line, and as sorted JSON; both list error-codes.
func TestFeatures(t *testing.T) {
	r := rig(t, t.TempDir(), nil, nil, "features")
	lines := strings.Split(strings.TrimSuffix(r.out, "\n"), "\n")
	if r.code != 0 || !slices.Contains(lines, "error-codes") || !slices.IsSorted(lines) {
		t.Fatalf("text: %+v", r)
	}
	if !slices.Contains(lines, "usage") {
		t.Fatalf("no usage: %v", lines)
	}
	r = rig(t, t.TempDir(), nil, nil, "features", "--json")
	var doc struct {
		Features []string `json:"features"`
	}
	if err := json.Unmarshal([]byte(r.out), &doc); r.code != 0 || err != nil || !slices.Equal(doc.Features, lines) {
		t.Fatalf("json: %+v (%v)", r, err)
	}
}
