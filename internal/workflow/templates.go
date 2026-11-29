package workflow

import (
	"embed"
	"sort"
	"strings"
)

//go:embed templates/*.json
var templates embed.FS

// Templates lists the starter workflows' names, sorted. They are not presets:
// Load does not accept them.
func Templates() []string {
	entries, _ := templates.ReadDir("templates")
	var out []string
	for _, e := range entries {
		out = append(out, strings.TrimSuffix(e.Name(), ".json"))
	}
	sort.Strings(out)
	return out
}

// Template returns the text of a starter workflow, or false when there is none
// of that name.
func Template(name string) ([]byte, bool) {
	if strings.ContainsAny(name, `/\.`) {
		return nil, false
	}
	data, err := templates.ReadFile("templates/" + name + ".json")
	return data, err == nil
}
