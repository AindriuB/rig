// Package features names what this rig can do, so a caller asks for a feature
// by name rather than comparing version strings.
package features

import "slices"

// names is every feature this build has. A task that adds one inserts its name.
var names = []string{
	"budgets",
	"claims",
	"error-codes",
	"eval-requirements",
	"eval-stats",
	"evals",
	"finding-resolution",
	"head-awareness",
	"situation",
	"usage",
	"wait-commit",
}

// List returns the feature names, sorted.
func List() []string {
	out := slices.Clone(names)
	slices.Sort(out)
	return out
}
