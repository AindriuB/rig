package claim

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func startFn(start uint64, alive bool, err error) func(int) (uint64, bool, error) {
	return func(int) (uint64, bool, error) { return start, alive, err }
}

func asker() Holder { return Holder{Machine: "m1", PID: 10, Start: 100, Session: "s1"} }

func TestJudge(t *testing.T) {
	a := asker()
	other := Holder{Machine: "m1", PID: 20, Start: 200, Session: "s2"}
	cases := []struct {
		name  string
		held  string
		start func(int) (uint64, bool, error)
		want  Judgement
	}{
		{"own", a.Token(), startFn(0, false, nil), Own},
		{"live", other.Token(), startFn(200, true, nil), Live},
		{"error is live", other.Token(), startFn(0, false, errors.New("boom")), Live},
		{"gone", other.Token(), startFn(0, false, nil), Dead},
		{"start differs", other.Token(), startFn(999, true, nil), Dead},
		{"other machine", Holder{Machine: "m2", PID: 20, Start: 200, Session: "s2"}.Token(), startFn(200, true, nil), Unknown},
		{"unparseable", "garbage", startFn(200, true, nil), Unknown},
	}
	for _, c := range cases {
		if got := Judge(a, c.held, c.start); got != c.want {
			t.Errorf("%s: Judge = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDecide(t *testing.T) {
	held := "x"
	cases := []struct {
		op    string
		cur   *string
		j     Judgement
		allow bool
		code  string
	}{
		{"claim", nil, Unknown, true, ""},
		{"claim", &held, Own, true, ""},
		{"claim", &held, Live, false, "claim-held"},
		{"claim", &held, Dead, true, ""},
		{"claim", &held, Unknown, false, "claim-held"},
		{"take-over", nil, Unknown, false, "claim-superseded"},
		{"take-over", &held, Own, true, ""},
		{"take-over", &held, Live, false, "claim-held"},
		{"take-over", &held, Dead, true, ""},
		{"take-over", &held, Unknown, true, ""},
	}
	for _, c := range cases {
		allow, code := Decide(c.op, c.cur, c.j)
		if allow != c.allow || code != c.code {
			t.Errorf("Decide(%s, set=%v, %v) = %v %q, want %v %q", c.op, c.cur != nil, c.j, allow, code, c.allow, c.code)
		}
	}
}

func TestMachineID(t *testing.T) {
	// Many fresh dirs and goroutines: a reader must never see a half-written id.
	var first string
	for n := 0; n < 300; n++ {
		dir := t.TempDir()
		var wg sync.WaitGroup
		ids := make([]string, 32)
		for i := range ids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				id, err := MachineID(dir)
				if err != nil {
					t.Error(err)
				}
				ids[i] = id
			}()
		}
		wg.Wait()
		for _, id := range ids {
			if id != ids[0] || len(id) != 32 {
				t.Fatalf("ids differ or are not 32 hex characters: %v", ids)
			}
		}
		if tmp, _ := filepath.Glob(filepath.Join(dir, "machine-id-*.tmp")); len(tmp) > 0 {
			t.Fatalf("temp files left behind: %v", tmp)
		}
		again, _ := MachineID(dir)
		if again != ids[0] {
			t.Fatalf("second call %q != %q", again, ids[0])
		}
		first = ids[0]
	}
	if host, _ := os.Hostname(); host != "" && strings.Contains(first, host) {
		t.Fatalf("id %q uses the hostname", first)
	}
}

func TestNewHolder(t *testing.T) {
	h, err := NewHolder("m1", os.Getpid(), "sess")
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseToken(h.Token())
	if err != nil || back != h {
		t.Fatalf("round trip: %+v, %v (want %+v)", back, err, h)
	}
	if _, err := NewHolder("m1", 0, "s"); !errors.Is(err, ErrNoPID) {
		t.Errorf("pid 0: %v", err)
	}
	if _, err := NewHolder("m1", 1<<22+12345, "s"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("dead pid: %v", err)
	}
	if _, err := NewHolder("m1", os.Getpid(), "a/b"); err == nil {
		t.Error("session with slash accepted")
	}
}
