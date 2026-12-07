package head

import (
	"context"
	"errors"
	"testing"
)

func TestJudge(t *testing.T) {
	for _, tc := range []struct {
		name, sha, head string
		present         bool
		want            Status
	}{
		{"head", "a", "a", true, Status{}},
		{"head not present", "a", "a", false, Status{}},
		{"no head", "a", "", true, Status{true, NoHead}},
		{"missing", "a", "b", false, Status{true, Missing}},
		{"older", "a", "b", true, Status{true, Older}},
	} {
		if got := Judge(tc.sha, tc.head, tc.present); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

type fake struct {
	calls   int
	present bool
	err     error
}

func (f *fake) HasCommit(context.Context, string) (bool, error) {
	f.calls++
	return f.present, f.err
}

func TestResolve(t *testing.T) {
	ctx := context.Background()
	f := &fake{present: true}
	if s, err := Resolve(ctx, f, "a", "a"); err != nil || s.Stale || f.calls != 0 {
		t.Errorf("at head: %+v %v calls=%d", s, err, f.calls)
	}
	if s, err := Resolve(ctx, f, "a", "b"); err != nil || s.Reason != Older || f.calls != 1 {
		t.Errorf("older: %+v %v calls=%d", s, err, f.calls)
	}
	f.present = false
	if s, _ := Resolve(ctx, f, "a", "b"); s.Reason != Missing {
		t.Errorf("missing: %+v", s)
	}
	boom := &fake{err: errors.New("boom")}
	if _, err := Resolve(ctx, boom, "a", "b"); err == nil {
		t.Error("want the git error")
	}
}
