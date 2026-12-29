package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// AC12: a well-formed tracker-push event is accepted on a task that is not
// linked; an empty marker, or a payload that is not a TrackerPushData, is
// refused.
func TestStampTrackerPush(t *testing.T) {
	log := sampleLog(t)
	good := TrackerPushData{Marker: "rig-t-0001", Kind: "jira", Host: "j.example", Project: "AB"}
	cases := []struct {
		name string
		data json.RawMessage
		ok   bool
	}{
		{"well formed", mustJSON(t, good), true},
		{"no marker", mustJSON(t, TrackerPushData{Kind: "jira"}), false},
		{"no kind", mustJSON(t, TrackerPushData{Marker: "rig-t-0001"}), false},
		{"not a payload", json.RawMessage(`["rig-t-0001"]`), false},
		{"torn", json.RawMessage(`{"marker":`), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Options{Now: func() time.Time { return t0 }}.Stamp(log, []Event{{Kind: KindTrackerPush, Data: tc.data}})
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if tc.ok && (len(out) != 1 || out[0].Kind != KindTrackerPush || out[0].Seq != len(log)+1) {
				t.Fatalf("stamped %+v", out)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Every Create attempt records its own intent, so a second intent for the
// same tracker is accepted and both are kept.
func TestStampTrackerPushRecordsSequentialIntents(t *testing.T) {
	o := Options{Now: func() time.Time { return t0 }}
	d := TrackerPushData{Marker: "rig-t-0001", Kind: "jira", Host: "j.example", Project: "AB"}
	log := sampleLog(t)
	for i := 0; i < 2; i++ {
		out, err := o.Stamp(log, []Event{{Kind: KindTrackerPush, Data: mustJSON(t, d)}})
		if err != nil {
			t.Fatalf("intent %d: %v", i+1, err)
		}
		log = append(log, out...)
	}
	n := 0
	for _, e := range log {
		if e.Kind == KindTrackerPush {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d intents recorded, want 2", n)
	}
}

// AC2: every event a write with Once stamps carries it, and the field is absent
// from the JSON line when there is none.
func TestStampOnce(t *testing.T) {
	log := sampleLog(t)
	two := []Event{{Kind: KindCount, Data: mustJSON(t, CountData{Counter: "n", By: 1})}, {Kind: KindCount, Data: mustJSON(t, CountData{Counter: "n", By: 1})}}
	out, err := Options{Now: func() time.Time { return t0 }, Once: "k"}.Stamp(log, two)
	if err != nil || len(out) != 2 {
		t.Fatalf("stamp: %v", err)
	}
	for _, e := range out {
		if e.Once != "k" {
			t.Fatalf("event %d once = %q", e.Seq, e.Once)
		}
	}
	plain, err := Options{Now: func() time.Time { return t0 }}.Stamp(log, two[:1])
	if err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(plain[0])
	if strings.Contains(string(line), "once") {
		t.Fatalf("once on a line with none set: %s", line)
	}
}

const testSha = "0123456789abcdef0123456789abcdef01234567"

// AC1, AC4: each row of the claim and eval Stamp table, with claim changes
// earlier in a batch counting for later events.
func TestStampClaimsAndEvals(t *testing.T) {
	base := sampleLog(t)
	claimed := append(append([]Event{}, base...), ev(t, 13, KindClaim, ClaimData{Action: ClaimActionClaim, ID: "C1", Holder: "h"}))
	claim := func(d ClaimData) Event { return ev(t, 0, KindClaim, d) }
	eval := func(d EvalData) Event { return ev(t, 0, KindEval, d) }
	withEval := append(append([]Event{}, base...), ev(t, 13, KindEval, EvalData{ID: "E1", Short: "e-0001", Stage: "verify", Verdict: "pass", Sha: testSha}))
	good := EvalData{Stage: "verify", Verdict: "pass", Sha: testSha}
	with := func(f func(*EvalData)) EvalData { d := good; f(&d); return d }
	cases := []struct {
		name string
		log  []Event
		in   []Event
		want error // nil: written; a sentinel; or errPlain
	}{
		{"eval ok", base, []Event{eval(good)}, nil},
		{"eval no stage", base, []Event{eval(with(func(d *EvalData) { d.Stage = "" }))}, errPlain},
		{"eval no verdict", base, []Event{eval(with(func(d *EvalData) { d.Verdict = "" }))}, errPlain},
		{"eval no sha", base, []Event{eval(with(func(d *EvalData) { d.Sha = "" }))}, errPlain},
		{"eval short sha", base, []Event{eval(with(func(d *EvalData) { d.Sha = "abc" }))}, errPlain},
		{"eval upper sha", base, []Event{eval(with(func(d *EvalData) { d.Sha = "0123456789ABCDEF0123456789abcdef01234567" }))}, errPlain},
		{"eval claim, none current", base, []Event{eval(with(func(d *EvalData) { d.Claim = "C1" }))}, ErrClaimSuperseded},
		{"eval claim current", claimed, []Event{eval(with(func(d *EvalData) { d.Claim = "C1" }))}, nil},
		{"eval claim stale", claimed, []Event{eval(with(func(d *EvalData) { d.Claim = "C0" }))}, ErrClaimSuperseded},
		{"claim ok", base, []Event{claim(ClaimData{Action: ClaimActionClaim, Holder: "h"})}, nil},
		{"claim held", claimed, []Event{claim(ClaimData{Action: ClaimActionClaim, Holder: "h2"})}, ErrClaimHeld},
		{"claim replaces with prev", claimed, []Event{claim(ClaimData{Action: ClaimActionClaim, Holder: "h2", Prev: "C1"})}, nil},
		{"claim no holder", base, []Event{claim(ClaimData{Action: ClaimActionClaim})}, errPlain},
		{"take-over ok", claimed, []Event{claim(ClaimData{Action: ClaimActionTakeOver, Holder: "h2", Prev: "C1"})}, nil},
		{"take-over none current", base, []Event{claim(ClaimData{Action: ClaimActionTakeOver, Holder: "h2", Prev: "C1"})}, ErrClaimSuperseded},
		{"take-over wrong prev", claimed, []Event{claim(ClaimData{Action: ClaimActionTakeOver, Holder: "h2", Prev: "C0"})}, ErrClaimSuperseded},
		{"take-over no holder", claimed, []Event{claim(ClaimData{Action: ClaimActionTakeOver, Prev: "C1"})}, errPlain},
		{"claim prev, none current", base, []Event{claim(ClaimData{Action: ClaimActionClaim, Holder: "h", Prev: "X"})}, ErrClaimSuperseded},
		{"release none current", base, []Event{claim(ClaimData{Action: ClaimActionRelease})}, ErrClaimSuperseded},
		{"take-over reuses id", claimed, []Event{
			claim(ClaimData{Action: ClaimActionTakeOver, ID: "B", Holder: "h2", Prev: "C1"}),
			claim(ClaimData{Action: ClaimActionTakeOver, ID: "C1", Holder: "h", Prev: "B"}),
			ev(t, 0, KindCount, CountData{Counter: "r", By: 1, Claim: "C1"}),
		}, ErrClaimSuperseded},
		{"claim reuses released id", claimed, []Event{
			claim(ClaimData{Action: ClaimActionRelease, ID: "C1"}),
			claim(ClaimData{Action: ClaimActionClaim, ID: "C1", Holder: "h"}),
		}, ErrClaimSuperseded},
		{"claim reuses id from earlier in batch", base, []Event{
			claim(ClaimData{Action: ClaimActionClaim, ID: "B1", Holder: "h"}),
			claim(ClaimData{Action: ClaimActionRelease, ID: "B1"}),
			claim(ClaimData{Action: ClaimActionClaim, ID: "B1", Holder: "h"}),
		}, ErrClaimSuperseded},
		{"eval repeats id", base, []Event{
			eval(with(func(d *EvalData) { d.ID = "E1" })),
			eval(with(func(d *EvalData) { d.ID = "E1" })),
		}, errPlain},
		{"eval repeats logged id", withEval, []Event{eval(with(func(d *EvalData) { d.ID = "E1" }))}, errPlain},
		{"release ok", claimed, []Event{claim(ClaimData{Action: ClaimActionRelease, ID: "C1"})}, nil},
		{"release wrong id", claimed, []Event{claim(ClaimData{Action: ClaimActionRelease, ID: "C0"})}, ErrClaimSuperseded},
		{"claim unknown action", base, []Event{claim(ClaimData{Action: "steal", Holder: "h"})}, errPlain},
		{"count stale", claimed, []Event{ev(t, 0, KindCount, CountData{Counter: "r", By: 1, Claim: "C0"})}, ErrClaimSuperseded},
		{"count current", claimed, []Event{ev(t, 0, KindCount, CountData{Counter: "r", By: 1, Claim: "C1"})}, nil},
		{"transition stale", claimed, []Event{ev(t, 0, KindTransition, TransitionData{To: "x", Claim: "C0"})}, ErrClaimSuperseded},
		{"transition unfenced", claimed, []Event{ev(t, 0, KindTransition, TransitionData{To: "x"})}, nil},
		{"finding bad sha", base, []Event{ev(t, 0, KindFinding, FindingData{Summary: "s", Sha: "zz"})}, errPlain},
		{"note bad sha", base, []Event{ev(t, 0, KindNote, NoteData{Text: "t", Sha: "zz"})}, errPlain},
		{"note good sha", base, []Event{ev(t, 0, KindNote, NoteData{Text: "t", Sha: testSha})}, nil},
		// AC4: the batch's own claim changes count for later events.
		{"batch claim then release", base, []Event{
			claim(ClaimData{Action: ClaimActionClaim, ID: "B1", Holder: "h"}),
			claim(ClaimData{Action: ClaimActionRelease, ID: "B1"}),
		}, nil},
		{"batch release then claim", claimed, []Event{
			claim(ClaimData{Action: ClaimActionRelease, ID: "C1"}),
			claim(ClaimData{Action: ClaimActionClaim, ID: "B1", Holder: "h"}),
		}, nil},
		{"batch claim then claim", base, []Event{
			claim(ClaimData{Action: ClaimActionClaim, ID: "B1", Holder: "h"}),
			claim(ClaimData{Action: ClaimActionClaim, ID: "B2", Holder: "h"}),
		}, ErrClaimHeld},
		{"batch claim then fenced eval", base, []Event{
			claim(ClaimData{Action: ClaimActionClaim, ID: "B1", Holder: "h"}),
			eval(with(func(d *EvalData) { d.Claim = "B1" })),
		}, nil},
		{"batch release then fenced eval", claimed, []Event{
			claim(ClaimData{Action: ClaimActionRelease, ID: "C1"}),
			eval(with(func(d *EvalData) { d.Claim = "C1" })),
		}, ErrClaimSuperseded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Options{Now: func() time.Time { return t0 }}.Stamp(tc.log, tc.in)
			switch {
			case tc.want == nil:
				if err != nil || len(out) != len(tc.in) {
					t.Fatalf("err = %v, out = %d, want written", err, len(out))
				}
				_, _, _, before := Fold(tc.log)
				_, _, _, after := Fold(append(append([]Event{}, tc.log...), out...))
				if after != before {
					t.Fatalf("fold skipped %d events, was %d: Stamp wrote an event the fold drops", after, before)
				}
			case errors.Is(tc.want, errPlain):
				if err == nil || errors.Is(err, ErrClaimHeld) || errors.Is(err, ErrClaimSuperseded) {
					t.Fatalf("err = %v, want a plain refusal", err)
				}
			default:
				if !errors.Is(err, tc.want) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
			}
		})
	}
}

// errPlain marks a refusal that is neither claim error.
var errPlain = errors.New("plain refusal")

// Stamp fills an eval's id and short id, and a claim's id, from the event.
func TestStampFillsEvalAndClaimIDs(t *testing.T) {
	out, err := Options{Now: func() time.Time { return t0 }}.Stamp(sampleLog(t), []Event{
		ev(t, 0, KindEval, EvalData{Stage: "verify", Verdict: "pass", Sha: testSha}),
		ev(t, 0, KindClaim, ClaimData{Action: ClaimActionClaim, Holder: "h"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var e EvalData
	var c ClaimData
	if err := json.Unmarshal(out[0].Data, &e); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out[1].Data, &c); err != nil {
		t.Fatal(err)
	}
	if e.ID != out[0].ID || !strings.HasPrefix(e.Short, EvalPrefix) || c.ID != out[1].ID {
		t.Fatalf("eval %+v, claim %+v", e, c)
	}
}

// A finding-status event's sha is empty or a full commit id, whoever writes it.
func TestStampFindingStatusSha(t *testing.T) {
	o := Options{Now: func() time.Time { return t0 }}
	log := sampleLog(t)
	added, err := o.Stamp(log, []Event{{Kind: KindFinding, Data: mustJSON(t, FindingData{ID: "f1", Severity: "P1", Summary: "s"})}})
	if err != nil {
		t.Fatal(err)
	}
	log = append(log, added...)
	for name, tc := range map[string]struct {
		sha string
		ok  bool
	}{
		"none":    {"", true},
		"sha-1":   {strings.Repeat("a", 40), true},
		"sha-256": {strings.Repeat("a", 64), true},
		"short":   {"abc123", false},
		"upper":   {strings.Repeat("A", 40), false},
		"non-hex": {strings.Repeat("g", 40), false},
	} {
		t.Run(name, func(t *testing.T) {
			d := FindingStatusData{Finding: "f1", Status: StatusFixed, Sha: tc.sha}
			out, err := o.Stamp(log, []Event{{Kind: KindFindingStatus, Data: mustJSON(t, d)}})
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if tc.ok && !strings.Contains(string(out[0].Data), tc.sha) {
				t.Errorf("stamped %s", out[0].Data)
			}
		})
	}
}

// Stamp accepts a usage event ValidUsage accepts and refuses every other.
func TestStampUsage(t *testing.T) {
	log := sampleLog(t)
	n := func(v int64) *int64 { return &v }
	good := func() UsageData {
		return UsageData{Source: "s", Model: "m", Session: "x", Tokens: UsageTokens{Input: n(1), Output: n(2), Reasoning: n(2)}}
	}
	cases := []struct {
		name string
		edit func(*UsageData)
		raw  string
		ok   bool
	}{
		{name: "well formed", edit: func(*UsageData) {}, ok: true},
		{name: "zero counts", edit: func(d *UsageData) { d.Tokens = UsageTokens{Input: n(0), Output: n(0)} }, ok: true},
		{name: "no source", edit: func(d *UsageData) { d.Source = "" }},
		{name: "no model", edit: func(d *UsageData) { d.Model = "" }},
		{name: "no session", edit: func(d *UsageData) { d.Session = "" }},
		{name: "no input", edit: func(d *UsageData) { d.Tokens.Input = nil }},
		{name: "no output", edit: func(d *UsageData) { d.Tokens.Output = nil }},
		{name: "negative", edit: func(d *UsageData) { d.Tokens.CacheRead = n(-1) }},
		{name: "reasoning above output", edit: func(d *UsageData) { d.Tokens.Reasoning = n(3) }},
		{name: "not a payload", raw: `["m"]`},
		{name: "torn", raw: `{"source":`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(tc.raw)
			if tc.edit != nil {
				d := good()
				tc.edit(&d)
				if ValidUsage(d) != tc.ok {
					t.Fatalf("ValidUsage(%+v) = %v", d, !tc.ok)
				}
				raw = mustJSON(t, d)
			}
			out, err := Options{Now: func() time.Time { return t0 }}.Stamp(log, []Event{{Kind: KindUsage, Data: raw}})
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if tc.ok && (len(out) != 1 || out[0].Kind != KindUsage || out[0].Seq != len(log)+1) {
				t.Fatalf("stamped %+v", out)
			}
		})
	}
}
