package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// A create that reports an error still owns what this push sent, so a refresh
// keeps the task's fields.
func TestTrackerPushCreateErrorOwnsSentFields(t *testing.T) {
	e := jiraMappedEnv(t)
	e.tr = createsThenFails{e.fk}
	short := e.task("bug", "", "type=Bug", "ac=one", "prio=high")
	if got := statusOf(t, e.pushJSON(t, 2, short)); got != "created-with-error" {
		t.Fatalf("status %q", got)
	}
	if got := strings.Join(e.linkOf(short).Owned, ","); got != "ac,body,tags,title,type,who" {
		t.Fatalf("owned %s", got)
	}

	e.tr = e.fk
	e.refreshRowOf(t, short)
	f := e.fieldsOf(short)
	got, _ := json.Marshal([]any{f["prio"], f["ac"], f["type"]})
	if string(got) != `["high",["one"],"Bug"]` {
		t.Fatalf("prio, ac, type = %s", got)
	}
}
