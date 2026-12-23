package workflow

import (
	"context"
	"testing"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/store/memstore"
)

func tryFile(t *testing.T, data string) TryReport {
	t.Helper()
	w, err := Parse([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := w.Try(context.Background(), memstore.New(store.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestTryPresetAndTemplates(t *testing.T) {
	for _, name := range []string{"basic", "kit-loop"} {
		var w *Workflow
		var err error
		if name == "basic" {
			w, _, err = Load("basic")
		} else {
			data, ok := Template(name)
			if !ok {
				t.Fatalf("no template %s", name)
			}
			w, err = Parse(data)
		}
		if err != nil {
			t.Fatal(err)
		}
		rep, err := w.Try(context.Background(), memstore.New(store.Options{}))
		if err != nil {
			t.Fatal(err)
		}
		if !rep.OK() {
			t.Errorf("%s: %+v", name, rep)
		}
		if len(rep.Moves) == 0 {
			t.Errorf("%s: no moves", name)
		}
	}
}

const deadEnd = `{"name":"x","version":1,"initial":"a",
 "states":{"a":{},"b":{},"z":{"final":true}},
 "transitions":[{"from":"a","to":"b"},{"from":"a","to":"z"}],
 "findings":{"severities":["p1"]}}`

func TestTryDeadEnd(t *testing.T) {
	rep := tryFile(t, deadEnd)
	if rep.OK() || len(rep.DeadEnds) != 1 || rep.DeadEnds[0] != "b" {
		t.Errorf("%+v", rep)
	}
}

const orphan = `{"name":"x","version":1,"initial":"a",
 "states":{"a":{},"o":{},"z":{"final":true}},
 "transitions":[{"from":"a","to":"z"},{"from":"o","to":"z"}],
 "findings":{"severities":["p1"]}}`

func TestTryUnreachableState(t *testing.T) {
	rep := tryFile(t, orphan)
	if rep.OK() || len(rep.Unreached) != 1 || rep.Unreached[0] != "o" {
		t.Errorf("%+v", rep)
	}
	found := false
	for _, m := range rep.Moves {
		if m.From == "o" && m.Status == MoveUnreachable {
			found = true
		}
	}
	if !found {
		t.Errorf("no unreachable move out of o: %+v", rep.Moves)
	}
}

func TestTryAssumedGates(t *testing.T) {
	rep := tryFile(t, `{"name":"x","version":1,"initial":"a",
 "states":{"a":{},"z":{"final":true}},
 "transitions":[{"from":"a","to":"z","takes":"sha","gates":[{"shaIsHead":true},{"command":["true"]}]}],
 "findings":{"severities":["p1"]}}`)
	if !rep.OK() || len(rep.Moves) != 1 || len(rep.Moves[0].Assumed) != 2 {
		t.Errorf("%+v", rep)
	}
}

func TestTryUnreachableStateNamedByGate(t *testing.T) {
	rep := tryFile(t, `{"name":"x","version":1,"initial":"a",
 "states":{"a":{},"b":{},"done":{"final":true},"merged":{"final":true}},
 "fields":{"depends":{"type":"tasks"}},
 "transitions":[{"from":"a","to":"b","gates":[{"dependsIn":["merged"]}]},{"from":"b","to":"done"}],
 "findings":{"severities":["p1"]}}`)
	if rep.OK() || len(rep.Unreached) != 1 || rep.Unreached[0] != "merged" {
		t.Errorf("%+v", rep)
	}
}

func TestTryUnreachedStateNamedByTrackerReport(t *testing.T) {
	rep := tryFile(t, `{"name":"x","version":1,"initial":"a",
 "states":{"a":{},"b":{},"done":{"final":true},"merged":{"final":true}},
 "transitions":[{"from":"a","to":"b"},{"from":"b","to":"done"}],
 "tracker":{"report":{"status":{"merged":"Done","done":"Done"}}},
 "findings":{"severities":["p1"]}}`)
	if rep.OK() || len(rep.Unreached) != 1 || rep.Unreached[0] != "merged" {
		t.Errorf("%+v", rep)
	}
}

func TestTryUnreachedStateWithShaBoundInitial(t *testing.T) {
	rep := tryFile(t, `{"name":"x","version":1,"initial":"a",
 "states":{"a":{"shaBound":true},"b":{},"c":{},"d":{},"done":{"final":true}},
 "onNewCommit":"c",
 "transitions":[{"from":"a","to":"b","takes":"sha"},{"from":"b","to":"done"},{"from":"c","to":"a","takes":"sha"},{"from":"d","to":"done"}],
 "findings":{"severities":["p1"]}}`)
	if rep.OK() || len(rep.Unreached) != 1 || rep.Unreached[0] != "d" {
		t.Errorf("%+v", rep)
	}
}

func TestAuditA5TryWalksOnNewCommitState(t *testing.T) {
	for name, src := range map[string]string{
		"later bound state": onNewCommitOnly,
		"bound initial": `{"name":"x","version":1,"initial":"b",
 "states":{"b":{"shaBound":true},"r":{},"s":{},"z":{"final":true}},
 "onNewCommit":"r",
 "transitions":[{"from":"b","to":"z"},{"from":"r","to":"s"},{"from":"s","to":"z"}],
 "findings":{"severities":["p1"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			rep := tryFile(t, src)
			if !rep.OK() {
				t.Fatalf("%+v", rep)
			}
			walked := false
			for _, m := range rep.Moves {
				walked = walked || (m.From == "r" && m.To == "s" && m.Status == MoveOK)
			}
			if !walked {
				t.Errorf("r → s not walked: %+v", rep.Moves)
			}
		})
	}
}
