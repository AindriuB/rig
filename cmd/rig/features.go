package main

import (
	"encoding/json"
	"fmt"

	"github.com/AindriuB/rig/internal/features"
)

// features implements `rig features`: one name per line, or {"features": [...]}.
func (a *app) features(args []string) int {
	fs := newFlags()
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil {
		return a.fail("features", "%v", err)
	}
	if len(pos) > 0 {
		return a.fail("features", "usage: rig features [--json]")
	}
	names := features.List()
	if *asJSON {
		out, err := json.Marshal(struct {
			Features []string `json:"features"`
		}{names})
		if err != nil {
			return a.fail("features", "%v", err)
		}
		_, _ = fmt.Fprintf(a.stdout, "%s\n", out)
		return 0
	}
	for _, n := range names {
		_, _ = fmt.Fprintln(a.stdout, n)
	}
	return 0
}
