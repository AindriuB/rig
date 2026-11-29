package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/tracker/trackertest"
)

// AC5: a queued when:linked hook over a linked and an unlinked task runs once
// and parks nothing.
func TestDeliverWhenLinked(t *testing.T) {
	hook := `{"name":"q","mode":"queued","from":"start","on":"enter:stopped","when":"linked","run":["hook-prog","{short}"]}`
	e := newDeliverEnv(t, hook)
	caps := tracker.Caps{Comment: true, SetStatus: true}
	fk := trackertest.New(caps, []tracker.Issue{{Key: "12", URL: "https://t.example/12", Title: "First", Type: "Task", Status: "Open"}}, []string{"In Progress"})
	e.trackerEnv(fk)
	e.mustRig("tracker", "pull", "12")
	plain := e.newTask("plain")
	e.mustRig("task", "move", plain, "stopped", "--reason", "r")
	e.mustRig("task", "move", "12-first", "stopped", "--reason", "r")
	r := e.deliver(context.Background())
	if r.code != 0 {
		t.Fatalf("deliver: %+v", r)
	}
	if got := e.fake.events(); len(got) != 1 {
		t.Fatalf("ran %d times: %v", len(got), got)
	}
	st := e.mustRig("hooks", "status", "--json")
	var out struct {
		Hooks []struct{ Parked []any }
	}
	if err := json.Unmarshal([]byte(st.out), &out); err != nil {
		t.Fatalf("status: %v\n%s", err, st.out)
	}
	for _, h := range out.Hooks {
		if len(h.Parked) != 0 {
			t.Fatalf("parked: %+v", h.Parked)
		}
	}
}
