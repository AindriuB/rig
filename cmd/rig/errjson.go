package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/gitref"
	"github.com/AindriuB/rig/internal/workflow"
)

// errBody is the value of the "error" key of a --json failure document.
type errBody struct {
	Code    errcode.Code          `json:"code"`
	Message string                `json:"message"`
	Task    string                `json:"task,omitempty"`
	Gates   []workflow.GateResult `json:"gates,omitempty"`
	Details map[string]any        `json:"details,omitempty"`
}

// ownsErrorDoc reports whether the command in args prints its own JSON
// document on failure; those commands keep their output and get no second one.
func ownsErrorDoc(args []string) bool {
	switch args[0] {
	case "clean", "update", "tracker":
		return true
	case "hooks":
		return len(args) > 1 && args[1] == "deliver"
	case "task":
		return len(args) > 1 && args[1] == "landed"
	}
	return false
}

// rigArgs is args up to what belongs to someone else: everything after "--",
// and for "hooks start" the child program's name and what follows it.
func rigArgs(args []string) []string {
	if len(args) >= 2 && args[0] == "hooks" && args[1] == "start" {
		i := 2
		for i < len(args) && args[i] == "--json" {
			i++
		}
		return args[:i]
	}
	if i := slices.Index(args, "--"); i >= 0 {
		return args[:i]
	}
	return args
}

// printErrorDoc writes the one failure document, when this run asked for JSON.
// It is the only place a failure document is built.
func (a *app) printErrorDoc(b errBody) {
	if !a.jsonErr {
		return
	}
	out, err := json.Marshal(struct {
		Error errBody `json:"error"`
	}{b})
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(a.stdout, "%s\n", out)
}

// failCode is fail with the code given rather than found from the arguments.
func (a *app) failCode(code errcode.Code, cmd, format string, args ...any) int {
	msg := fmt.Sprintf(format, args...)
	_, _ = fmt.Fprintf(a.stderr, "rig %s: %s\n", cmd, msg)
	a.printErrorDoc(errBody{Code: code, Message: msg})
	return 2
}

// failUsage is fail for a bad argument or argument value: the error it
// prints carries the usage code.
func (a *app) failUsage(cmd, format string, args ...any) int {
	return a.fail(cmd, "%v", errcode.Usagef(format, args...))
}

// classify finds the code for a failure from the errors among its arguments,
// and from the message when it is a usage error.
func classify(msg string, args []any) (errcode.Code, map[string]any) {
	for _, x := range args {
		err, ok := x.(error)
		if !ok {
			continue
		}
		var amb *store.AmbiguousError
		var inv *workflow.InvalidError
		switch c, coded := errcode.Of(err); {
		case coded:
			return c, nil
		case errors.As(err, &amb):
			return errcode.AmbiguousTask, map[string]any{"ref": amb.Ref, "matches": amb.Matches}
		case errors.Is(err, store.ErrNotFound):
			return errcode.UnknownTask, nil
		case errors.As(err, &inv):
			return errcode.WorkflowInvalid, nil
		case errors.Is(err, gitref.ErrConflict):
			return errcode.Conflict, nil
		}
	}
	for _, s := range []string{"usage: ", "unknown option ", " needs a value"} {
		if strings.Contains(msg, s) {
			return errcode.Usage, nil
		}
	}
	return errcode.Other, nil
}
