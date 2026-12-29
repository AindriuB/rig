package main

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/store"
)

// usageArgs is an accepted call for ref, with each flag in set replaced or,
// when the flag is not among the base ones, added.
func usageArgs(ref string, set ...string) []string {
	args := []string{"task", "usage", ref, "--source", "claude-code", "--model", "m1", "--session", "s1", "--input", "10", "--output", "20"}
	for i := 0; i+1 < len(set); i += 2 {
		if at := slices.Index(args, set[i]); at >= 0 {
			args[at+1] = set[i+1]
			continue
		}
		args = append(args, set[i], set[i+1])
	}
	return args
}

func without(args []string, flag string) []string {
	at := slices.Index(args, flag)
	return slices.Delete(slices.Clone(args), at, at+2)
}

// record writes d straight to the store, as any writer may.
func (e *taskEnv) record(slug string, d store.UsageData) {
	e.t.Helper()
	ev, err := store.NewEvent(store.KindUsage, d)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.Update(context.Background(), slug, func(store.Task, []store.Finding) ([]store.Event, error) {
		return []store.Event{ev}, nil
	}); err != nil {
		e.t.Fatal(err)
	}
}

// usageOf is the records `rig task show --json` gives, as raw JSON objects.
func usageOf(t *testing.T, r result) []map[string]any {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("task show: %+v", r)
	}
	var doc struct {
		Usage []map[string]any `json:"usage"`
	}
	if err := json.Unmarshal([]byte(r.out), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Usage
}

func TestTaskUsageRefusals(t *testing.T) {
	e := newOnceEnv(t)
	e.newTask("a")
	e.newTask("ok")
	// The same call without a fault is accepted.
	e.must(usageArgs("ok", "--agent", "g", "--agent-type", "t", "--cache-read", "1", "--cache-write", "1",
		"--cache-write-5m", "1", "--cache-write-1h", "1", "--reasoning", "20", "--actor", "me", "--once", "k")...)
	e.must(usageArgs("ok", "--input", "9223372036854775807", "--output", "0")...)
	before := len(e.events("a"))

	// refused runs args against a store that must not be opened.
	refused := func(name, flag string, args []string) {
		t.Helper()
		var out, errOut bytes.Buffer
		a := &app{stdout: &out, stderr: &errOut, cwd: e.repo, now: tick(), getenv: func(k string) string { return e.env[k] }}
		a.store = func(context.Context, string) (store.Store, error) {
			t.Errorf("%s: opened the store", name)
			return a.openStore(context.Background(), e.repo)
		}
		// Ahead of args, so a flag left without a value stays last.
		code := a.run(context.Background(), slices.Concat(args[:2], []string{"--json", "--repo", e.repo}, args[2:]))
		var doc struct {
			Error struct{ Code string }
		}
		_ = json.Unmarshal(out.Bytes(), &doc)
		if code != 2 || doc.Error.Code != "usage" || !strings.Contains(errOut.String(), flag) || strings.Contains(errOut.String(), "zzmark") {
			t.Errorf("%s: exit %d, out %q, stderr %q", name, code, out.String(), errOut.String())
		}
	}
	for _, f := range []string{"--source", "--model", "--session", "--input", "--output"} {
		refused("missing "+f, f, without(usageArgs("a"), f))
	}
	counts := []string{"--input", "--output", "--cache-read", "--cache-write", "--cache-write-5m", "--cache-write-1h", "--reasoning"}
	names := []string{"--source", "--model", "--session", "--agent", "--agent-type"}
	for _, f := range append(slices.Clone(names), counts...) {
		for _, v := range []string{"", "  "} {
			refused(f+" "+v, f, usageArgs("a", f, v))
		}
	}
	for _, f := range names {
		for _, v := range []string{"zzmark\x1b", "zzmark\x00", "zzmark\u200b", "zzmark\u2028", "zzmark\u2029", "zzmark\xff", " zzmark", "zzmark ", "zzmark\u00a0"} {
			refused(f+" "+v, f, usageArgs("a", f, v))
		}
	}
	for _, f := range counts {
		for _, v := range []string{"-1", "+1", "1.5", "zzmark", "1,000", " 1", "9223372036854775808"} {
			refused(f+" "+v, f, usageArgs("a", f, v))
		}
	}
	refused("reasoning above output", "--reasoning", usageArgs("a", "--reasoning", "21"))
	refused("no task", "usage:", append([]string{"task", "usage"}, usageArgs("a")[3:]...))
	refused("two tasks", "usage:", append(usageArgs("a"), "b"))
	refused("unknown flag", "unknown option", append(usageArgs("a"), "--tokens", "1"))
	refused("flag without value", "needs a value", append(usageArgs("a"), "--agent"))
	refused("empty actor", "--actor", usageArgs("a", "--actor", ""))
	refused("empty once", "--once", usageArgs("a", "--once", ""))

	if n := len(e.events("a")); n != before {
		t.Fatalf("refusals wrote %d events", n-before)
	}
}

func TestTaskUsageRecord(t *testing.T) {
	e := newOnceEnv(t)
	e.newTask("a")
	n := func() int { return onceKindCount(e.events("a"), store.KindUsage) }
	// run records and reports the usage events the log then holds.
	run := func(want bool, args []string) {
		t.Helper()
		before := n()
		r := e.must(append(args, "--json")...)
		if decodeObj(t, r.out)["recorded"] != want {
			t.Fatalf("%v: %s", args, r.out)
		}
		wrote := 0
		if want {
			wrote = 1
		}
		if n() != before+wrote {
			t.Fatalf("%v: wrote %d events, want %d", args, n()-before, wrote)
		}
	}
	full := usageArgs("a", "--cache-read", "0", "--cache-write", "3")
	run(true, full)
	run(false, full)
	run(true, usageArgs("a", "--cache-read", "0", "--cache-write", "3", "--input", "11"))
	run(true, usageArgs("a", "--cache-read", "0", "--cache-write", "3", "--input", "4"))
	run(true, usageArgs("a", "--cache-read", "0", "--input", "4")) // cache-write left out
	recs := usageOf(t, e.must("task", "show", "a", "--json"))
	want := []map[string]any{{"source": "claude-code", "model": "m1", "session": "s1",
		"tokens": map[string]any{"input": 4.0, "output": 20.0, "cacheRead": 0.0}}}
	if !reflect.DeepEqual(recs, want) {
		t.Fatalf("records = %v, want %v", recs, want)
	}
	typed := usageArgs("a", "--cache-read", "0", "--input", "4", "--agent-type", "reviewer")
	run(true, typed)
	run(false, typed)
	if recs := usageOf(t, e.must("task", "show", "a", "--json")); len(recs) != 1 || recs[0]["agentType"] != "reviewer" {
		t.Fatalf("records = %v", recs)
	}
	// Each part of the key makes its own record.
	for _, f := range []string{"--source", "--model", "--session", "--agent"} {
		run(true, usageArgs("a", f, "other"))
	}
	if recs := usageOf(t, e.must("task", "show", "a", "--json")); len(recs) != 5 {
		t.Fatalf("%d records, want 5: %v", len(recs), recs)
	}
}

func TestTaskUsageAnyState(t *testing.T) {
	e := budgetEnv(t)
	for _, args := range [][]string{
		{"task", "drop", "x", "--reason", "r"},
		{"task", "new", "--slug", "y", "--title", "Y"},
		{"task", "claim", "y", "--pid", me(), "--session", "other"},
	} {
		if r := e.rig(t, args...); r.code != 0 {
			t.Fatalf("%v: %+v", args, r)
		}
	}
	for _, ref := range []string{"x", "y"} {
		show := func() map[string]any { return decodeObj(t, e.rig(t, "task", "show", ref, "--json").out) }
		before := show()
		if r := e.rig(t, usageArgs(ref)...); r.code != 0 {
			t.Fatalf("usage on %s: %+v", ref, r)
		}
		after := show()
		if after["usage"] == nil || after["state"] != before["state"] || !reflect.DeepEqual(after["claim"], before["claim"]) {
			t.Fatalf("%s: before %v, after %v", ref, before, after)
		}
	}
	y := decodeObj(t, e.rig(t, "task", "show", "y", "--json").out)
	if y["claim"] == nil {
		t.Fatalf("y is not claimed: %v", y)
	}
}

func TestTaskUsageChangesNoGate(t *testing.T) {
	// moves runs the same moves, recording usage between them when asked, and
	// returns what each said.
	moves := func(usage bool, e *taskEnv, steps [][]string) []string {
		var out []string
		for i, step := range steps {
			if usage {
				if r := e.rig(usageArgs("a", "--input", strings.Repeat("9", i+1))...); r.code != 0 {
					t.Fatalf("usage: %+v", r)
				}
			}
			r := e.rig(append([]string{"task", "move", "a"}, step...)...)
			out = append(out, strings.Join(append(step, r.errOut), " ")+" "+string(rune('0'+r.code)))
		}
		return out
	}
	steps := [][]string{
		{"done"},
		{"stopped", "--reason", "r"},
		{"$previous"},
		{"open"},
		{"done"},
	}
	var got [2][]string
	for i, usage := range []bool{false, true} {
		e := newTaskEnv(t)
		e.newTask("a")
		got[i] = moves(usage, e, steps)
	}
	// The short ids differ, and no message names one.
	if !reflect.DeepEqual(got[0], got[1]) {
		t.Fatalf("without usage %q\nwith usage %q", got[0], got[1])
	}
	if !strings.HasSuffix(got[0][0], " 1") || !strings.HasSuffix(got[0][1], " 0") {
		t.Fatalf("the moves do not both pass and fail: %q", got[0])
	}

	// A budgeted move at its cap.
	var capped [2][]string
	for i, usage := range []bool{false, true} {
		e := budgetEnv(t)
		for range 4 {
			for _, to := range []string{"parked", "open"} {
				if usage {
					if r := e.rig(t, usageArgs("x", "--input", "999999999")...); r.code != 0 {
						t.Fatalf("usage: %+v", r)
					}
				}
				r := e.rig(t, "task", "move", "x", to, "--json")
				said := to
				if r.code != 0 {
					// The code and each gate result; neither names the task.
					d, _ := oneDoc(t, r.out)["error"].(map[string]any)
					b, err := json.Marshal([]any{d["code"], d["gates"]})
					if err != nil {
						t.Fatal(err)
					}
					said += " " + string(b)
				}
				capped[i] = append(capped[i], said)
			}
		}
	}
	if !reflect.DeepEqual(capped[0], capped[1]) || !strings.Contains(strings.Join(capped[0], "\n"), "cap-reached") {
		t.Fatalf("without usage %q\nwith usage %q", capped[0], capped[1])
	}
}

// showUsage records the spec's records: two of them are claude-sonnet-5-6's.
func showUsage(t *testing.T) *taskEnv {
	t.Helper()
	e := newTaskEnv(t)
	e.newTask("a")
	for _, set := range [][]string{
		{"--model", "claude-sonnet-5-6", "--input", "5", "--cache-read", "10000", "--cache-write-5m", "6000", "--output", "400", "--reasoning", "100"},
		{"--model", "claude-haiku-5-5", "--input", "8", "--cache-read", "29785", "--cache-write", "10765", "--output", "349"},
		{"--model", "claude-sonnet-5-6", "--session", "s2", "--input", "3", "--cache-read", "1571", "--cache-write-1h", "687", "--output", "10"},
	} {
		if r := e.rig(usageArgs("a", set...)...); r.code != 0 {
			t.Fatalf("usage: %+v", r)
		}
	}
	return e
}

func TestTaskUsageShow(t *testing.T) {
	e := showUsage(t)
	if r := e.rig("task", "count", "a", "rounds"); r.code != 0 {
		t.Fatalf("count: %+v", r)
	}
	const table = `## Usage

model              input  cache read  cache write  output   total
claude-haiku-5-5       8      29,785       10,765     349  40,907
claude-sonnet-5-6      8      11,571        6,687     410  18,676
total                 16      41,356       17,452     759  59,583
`
	r := e.rig("task", "show", "a")
	if r.code != 0 || !strings.HasSuffix(r.out, "\n## Counters\n\n- rounds: 1\n\n"+table) {
		t.Fatalf("text:\n%s", r.out)
	}
	const md = `## Usage

| model | input | cache read | cache write | output | total |
| --- | ---: | ---: | ---: | ---: | ---: |
| claude-haiku-5-5 | 8 | 29,785 | 10,765 | 349 | 40,907 |
| claude-sonnet-5-6 | 8 | 11,571 | 6,687 | 410 | 18,676 |
| total | 16 | 41,356 | 17,452 | 759 | 59,583 |
`
	r = e.rig("task", "show", "a", "--markdown")
	if r.code != 0 || !strings.HasSuffix(r.out, "\n\n"+md) {
		t.Fatalf("markdown:\n%s", r.out)
	}
	recs := usageOf(t, e.rig("task", "show", "a", "--json"))
	sums := map[string]float64{}
	for _, rec := range recs {
		for k, v := range rec["tokens"].(map[string]any) {
			switch k {
			case "cacheWrite", "cacheWrite5m", "cacheWrite1h":
				k = "cacheWrite"
			}
			sums[k] += v.(float64)
		}
	}
	want := map[string]float64{"input": 16, "cacheRead": 41356, "cacheWrite": 17452, "output": 759, "reasoning": 100}
	if len(recs) != 3 || !reflect.DeepEqual(sums, want) {
		t.Fatalf("%d records, sums %v", len(recs), sums)
	}
}

func TestTaskUsageShowCells(t *testing.T) {
	e := newTaskEnv(t)
	e.newTask("a")
	one, zero, huge := int64(1), int64(0), int64(9223372036854775807)
	e.record("a", store.UsageData{Source: "s", Model: "é", Session: "x", Tokens: store.UsageTokens{Input: &huge, Output: &one}})
	e.record("a", store.UsageData{Source: "s", Model: "x|<b>&\\\x1b\ny", Session: "x", Tokens: store.UsageTokens{Input: &one, Output: &one, CacheRead: &zero}})

	r := e.rig("task", "show", "a")
	const text = `## Usage

model                                 input  cache read  cache write  output                      total
x|<b>&\\x1b\x0ay                          1           0            -       1                          2
é                 9,223,372,036,854,775,807           -            -       1  9,223,372,036,854,775,807
total             9,223,372,036,854,775,807           0            -       2  9,223,372,036,854,775,807
`
	if r.code != 0 || !strings.HasSuffix(r.out, "\n"+text) {
		t.Fatalf("text:\n%s", r.out)
	}
	r = e.rig("task", "show", "a", "--markdown")
	const row = "\n| x\\|&lt;b&gt;&amp;\\\\\\\\x1b y | 1 | 0 | - | 1 | 2 |\n"
	if r.code != 0 || !strings.Contains(r.out, row) {
		t.Fatalf("markdown, want %q:\n%s", row, r.out)
	}
}

func TestTaskUsageOutput(t *testing.T) {
	e := newTaskEnv(t)
	short := e.newTask("a")["short"].(string)
	args := usageArgs("a", "--cache-read", "1000", "--reasoning", "5")
	line := "a (" + short + ")  claude-code  m1  1030  "
	for _, want := range []string{"recorded", "already recorded"} {
		if r := e.rig(args...); r.code != 0 || r.out != line+want+"\n" {
			t.Fatalf("%s: %+v", want, r)
		}
	}
	rec := map[string]any{"source": "claude-code", "model": "m1", "session": "s1",
		"tokens": map[string]any{"input": 10.0, "output": 20.0, "cacheRead": 1000.0, "reasoning": 5.0}}
	for _, c := range []struct {
		args     []string
		recorded bool
	}{{usageArgs("a", "--model", "m2"), true}, {usageArgs("a", "--model", "m2"), false}, {args, false}} {
		r := e.rig(append(c.args, "--json")...)
		if r.code != 0 {
			t.Fatalf("%+v", r)
		}
		doc := decodeObj(t, r.out)
		if len(doc) != 3 || doc["task"] != short || doc["recorded"] != c.recorded || doc["usage"] == nil {
			t.Fatalf("doc = %v", doc)
		}
		if doc["usage"].(map[string]any)["model"] == "m1" && !reflect.DeepEqual(doc["usage"], rec) {
			t.Fatalf("usage = %v, want %v", doc["usage"], rec)
		}
	}
}

func TestTaskUsageOnce(t *testing.T) {
	e := newOnceEnv(t)
	e.newTask("a")
	n := func() int { return onceKindCount(e.events("a"), store.KindUsage) }
	e.must(usageArgs("a", "--once", "k")...)
	if r := e.rig(usageArgs("a", "--input", "99", "--once", "k")...); r.code != 0 || r.out != repeatLine {
		t.Fatalf("repeat: %+v", r)
	}
	if r := e.rig(append(usageArgs("a", "--input", "99", "--once", "k"), "--json")...); r.code != 0 || r.out != `{"repeat":true,"once":"k"}`+"\n" {
		t.Fatalf("json repeat: %+v", r)
	}
	if n() != 1 {
		t.Fatalf("%d usage events, want 1", n())
	}
	// A run that wrote nothing leaves its key unrecorded.
	e.must(usageArgs("a", "--once", "k2")...)
	e.must(usageArgs("a", "--input", "99", "--once", "k2")...)
	if n() != 2 {
		t.Fatalf("%d usage events, want 2", n())
	}
}

func TestTaskUsageHook(t *testing.T) {
	e := newHookEnv(t, kindHooks("usage"))
	short := e.newTask("h")
	e.mustRig(usageArgs(short)...)
	e.mustRig(usageArgs(short)...)
	got := e.delivered()
	if len(got) != 1 || kindOf(got[0]) != "usage" {
		t.Fatalf("delivered: %v", got)
	}
	recs, _ := got[0]["task"].(map[string]any)["usage"].([]any)
	if len(recs) != 1 || recs[0].(map[string]any)["model"] != "m1" {
		t.Fatalf("payload usage = %v", recs)
	}
}
