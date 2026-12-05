package errcode

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

// AC1: the lists are pinned; adding, removing or renaming a code fails here.
func TestCodeListsPinned(t *testing.T) {
	top := "usage unknown-task unknown-finding unknown-note ambiguous-task workflow-invalid no-transition gate-refused conflict " +
		"forge-unavailable cap-reached claim-held claim-superseded holder-invalid eval-refused sha-unknown error"
	gate := "history-unreadable findings-open head-moved sha-mismatch depends-waiting field-unset cap-reached " +
		"command-refused gate-invalid evidence-missing evidence-stale evidence-failed claim-held claim-superseded"
	for name, c := range map[string]struct {
		got  []Code
		want string
	}{"top-level": {TopLevel(), top}, "gate": {Gate(), gate}} {
		var got string
		for i, g := range c.got {
			if i > 0 {
				got += " "
			}
			got += string(g)
		}
		if got != c.want {
			t.Errorf("%s codes = %q, want %q", name, got, c.want)
		}
	}
	if len(slices.Compact(slices.Sorted(slices.Values(TopLevel())))) != 17 {
		t.Errorf("top-level codes are not unique")
	}
}

func TestOfFindsWrappedCode(t *testing.T) {
	err := fmt.Errorf("outer: %w", New(ClaimHeld, errors.New("held")))
	if c, ok := Of(err); !ok || c != ClaimHeld {
		t.Fatalf("Of = %q, %v", c, ok)
	}
	if _, ok := Of(errors.New("plain")); ok {
		t.Fatal("Of found a code in a plain error")
	}
}
