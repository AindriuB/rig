package main

import (
	"os"
	"strings"
	"testing"
)

const inlineHook = `{"name":"inl","on":"kind:*","run":["hook-prog","{short}"]}`

// AC1
func TestHooksInitSavesCursorAndDeliversLater(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	a := e.newTask("a")
	e.note(a)
	r := e.mustRig("hooks", "init", "q")
	if r.out != "q: cursor set at the current tips\n" {
		t.Fatalf("out = %q", r.out)
	}
	if mustLoad(t, e.statePath()).Cursor == nil {
		t.Fatal("no cursor saved")
	}
	e.note(a)
	later := e.ids(a)
	want := later[len(later)-1]
	r = e.pass()
	if strings.Contains(r.errOut, "starting at the current tips") {
		t.Fatalf("first-pass warning printed: %q", r.errOut)
	}
	if got := e.fake.events(); !eq(got, []string{want}) {
		t.Fatalf("delivered %v, want [%s]", got, want)
	}
}

func TestHooksInitJSON(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	r := e.mustRig("hooks", "init", "q", "--json")
	if r.out != "{\"hook\":\"q\",\"set\":true}\n" {
		t.Fatalf("out = %q", r.out)
	}
}

// AC2
func TestHooksInitTwiceRefused(t *testing.T) {
	e := newDeliverEnv(t, queuedHook)
	e.mustRig("hooks", "init", "q")
	before, err := os.ReadFile(e.statePath())
	if err != nil {
		t.Fatal(err)
	}
	r := e.rig("hooks", "init", "q")
	if r.code != 1 || !strings.Contains(r.errOut, "q already has a cursor; it delivers from there") {
		t.Fatalf("second init = %+v", r)
	}
	after, _ := os.ReadFile(e.statePath())
	if string(before) != string(after) {
		t.Fatalf("state changed:\n%s\n%s", before, after)
	}
}

// AC3
func TestHooksInitRefusesFromStart(t *testing.T) {
	e := newDeliverEnv(t, fromStart(queuedHook))
	r := e.rig("hooks", "init", "q")
	if r.code != 1 || !strings.Contains(r.errOut, "q is from: start; it needs no init") {
		t.Fatalf("init = %+v", r)
	}
	if _, err := os.Stat(e.statePath()); !os.IsNotExist(err) {
		t.Fatalf("state file written: %v", err)
	}
}

// AC4
func TestHooksInitUnknownOrInlineHook(t *testing.T) {
	e := newDeliverEnv(t, queuedHook+","+inlineHook)
	for _, args := range [][]string{{"hooks", "init", "nope"}, {"hooks", "init", "inl"}} {
		if r := e.rig(args...); r.code != 1 {
			t.Errorf("%v = %+v", args, r)
		}
	}
	if r := e.rig("hooks", "init"); r.code != 2 {
		t.Errorf("no hook name = %+v", r)
	}
	if _, err := os.Stat(e.statePath()); !os.IsNotExist(err) {
		t.Fatalf("state file written: %v", err)
	}
}
