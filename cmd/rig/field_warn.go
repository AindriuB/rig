package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/AindriuB/rig/internal/workflow"
)

// pathValue is a plain value of a paths field, as stored.
type pathValue struct{ field, item string }

// fieldValues picks the plain paths values from --field arguments, in order.
func fieldValues(defs map[string]workflow.Field, args []string) []pathValue {
	var vals []pathValue
	for _, kv := range args {
		name, raw, _ := strings.Cut(kv, "=")
		if item, ok := workflow.PlainPathItem(defs[name], raw); ok {
			vals = append(vals, pathValue{name, item})
		}
	}
	return vals
}

// editValues lists task edit's plain paths values by field name.
func editValues(plain map[string]string) []pathValue {
	var vals []pathValue
	for _, name := range sortedNames(plain) {
		vals = append(vals, pathValue{name, plain[name]})
	}
	return vals
}

// warnPaths warns, after the write, of each value that reads like several
// items and was stored as one. edit marks the values of task edit.
func (a *app) warnPaths(ctx context.Context, cmd string, w *work, vals []pathValue, edit bool) {
	for _, v := range vals {
		what, advice := "commas", "repeat --field or pass a JSON array"
		if edit {
			advice = "write a JSON array"
		}
		switch {
		case edit && strings.Contains(v.item, "\n"):
			what = "line breaks"
		case !strings.Contains(v.item, ","):
			continue
		default:
			// The matcher of rig context. A failed listing warns too.
			if files, err := w.repo.LsFiles(ctx, globSpecs([]string{v.item})); err == nil && len(files) > 0 {
				continue
			}
		}
		_, _ = fmt.Fprintf(a.stderr, "rig %s: warning: field %s: %q is one item, %s included; for several, %s\n",
			cmd, v.field, v.item, what, advice)
	}
}
