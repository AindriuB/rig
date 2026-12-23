package hookstate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/proc"
)

func writeLease(t *testing.T, dir, hook string, h Holder) {
	t.Helper()
	if err := writeAtomic(leasePath(dir, hook), h); err != nil {
		t.Fatal(err)
	}
}

func ownStart(t *testing.T) uint64 {
	t.Helper()
	s, ok, err := proc.StartTime(os.Getpid())
	if err != nil || !ok {
		t.Fatalf("own start: %v %v", ok, err)
	}
	return s
}

func TestAC3LiveHolderKeepsLeaseDespiteOldBeat(t *testing.T) {
	dir := t.TempDir()
	l, err := Acquire(dir, "chat")
	if err != nil {
		t.Fatal(err)
	}
	h := l.me
	h.Beat = time.Now().Add(-24 * time.Hour)
	writeLease(t, dir, "chat", h)
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(leasePath(dir, "chat"), old, old)
	_, err = Acquire(dir, "chat")
	var he *HeldError
	if !errors.As(err, &he) || he.Holder.PID != os.Getpid() {
		t.Fatalf("err %v", err)
	}
	beat, live, err := Beat(dir, "chat")
	if err != nil || !live || time.Since(beat) < 23*time.Hour {
		t.Fatalf("beat %v %v %v", beat, live, err)
	}
	if err := l.Touch(); err != nil {
		t.Fatal(err)
	}
	if beat, _, _ := Beat(dir, "chat"); time.Since(beat) > time.Minute {
		t.Fatal("touch did not refresh")
	}
}

func TestAC4ExitedChildIsTakenOver(t *testing.T) {
	cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestHelperSleep$")
	cmd.Env = append(os.Environ(), "RIG_SLEEP_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := false
	defer func() {
		if !reaped {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	pid := cmd.Process.Pid
	var start uint64
	for i := 0; i < 100; i++ {
		s, ok, err := proc.StartTime(pid)
		if err == nil && ok {
			start = s
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if start == 0 {
		t.Fatal("no start time for running child")
	}
	dir := t.TempDir()
	writeLease(t, dir, "chat", Holder{PID: pid, Start: start, Token: "x", Beat: time.Now()})
	if _, live, _ := Beat(dir, "chat"); !live {
		t.Fatal("running child reported not live")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	// Not reaped yet: proc.StartTime of the killed child returns start 0
	// (its dead-process check: zombie or exited), so the lease's recorded
	// start no longer matches and Beat reports not live. Disabling that
	// check makes the dead child report its real start, and this fails.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, live, _ := Beat(dir, "chat")
		if !live {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("exited child still reported live")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := Acquire(dir, "chat"); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	reaped = true
}

// TestHelperSleep is not a test: with RIG_SLEEP_HELPER set it sleeps so
// TestAC4ExitedChildIsTakenOver has a child process to start and kill.
func TestHelperSleep(t *testing.T) {
	if os.Getenv("RIG_SLEEP_HELPER") != "1" {
		t.Skip("helper for TestAC4ExitedChildIsTakenOver")
	}
	time.Sleep(time.Minute)
}

func TestAC5DifferentStartTimeIsTakenOver(t *testing.T) {
	dir := t.TempDir()
	writeLease(t, dir, "chat", Holder{PID: os.Getpid(), Start: ownStart(t) + 12345, Token: "x", Beat: time.Now()})
	if _, err := Acquire(dir, "chat"); err != nil {
		t.Fatal(err)
	}
}

func TestAC6OneWinnerOnStaleLease(t *testing.T) {
	dir := t.TempDir()
	writeLease(t, dir, "chat", Holder{PID: os.Getpid(), Start: ownStart(t) + 1, Token: "x", Beat: time.Now()})
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := Acquire(dir, "chat"); err == nil {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if n := wins.Load(); n != 1 {
		t.Fatalf("%d winners", n)
	}
}

func TestAC7ReleaseAfterTakeoverKeepsNewHolder(t *testing.T) {
	dir := t.TempDir()
	old, err := Acquire(dir, "chat")
	if err != nil {
		t.Fatal(err)
	}
	// Make the first lease stale, then let another acquirer take over.
	h := old.me
	h.Start++
	writeLease(t, dir, "chat", h)
	nl, err := Acquire(dir, "chat")
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Touch(); err == nil {
		t.Fatal("Touch after takeover succeeded")
	}
	if h, _ := readLease(leasePath(dir, "chat")); h == nil || h.Token != nl.me.Token {
		t.Fatal("Touch disturbed the new holder's lease")
	}
	if err := old.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(dir, "chat"); err == nil {
		t.Fatal("new holder's lease was removed")
	}
	if err := nl.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(dir, "chat"); err != nil {
		t.Fatal(err)
	}
}

func TestUnparsableLeaseIsStale(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(leasePath(dir, "chat"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(dir, "chat"); err != nil {
		t.Fatal(err)
	}
}

// Another machine's lease is judged by its beat alone, whatever its pid.
func TestAuditC4OtherMachineJudgedByBeat(t *testing.T) {
	for name, start := range map[string]uint64{"pid runs here": ownStart(t), "pid does not": ownStart(t) + 1} {
		dir := t.TempDir()
		h := Holder{PID: os.Getpid(), Start: start, Token: "x", Machine: "there", Beat: time.Now().Add(-Stale + 10*time.Second)}
		writeLease(t, dir, "chat", h)
		var he *HeldError
		if _, err := Acquire(dir, "chat", "here"); !errors.As(err, &he) {
			t.Fatalf("%s: fresh beat: %v", name, err)
		}
		h.Beat = time.Now().Add(-Stale)
		writeLease(t, dir, "chat", h)
		if _, live, err := Inspect(dir, "chat", "here"); err != nil || live {
			t.Fatalf("%s: stale beat: live %v %v", name, live, err)
		}
		if _, err := Acquire(dir, "chat", "here"); err != nil {
			t.Fatalf("%s: stale beat: %v", name, err)
		}
		if got, _, _ := Inspect(dir, "chat", "here"); got == nil || got.Machine != "here" {
			t.Fatalf("%s: new lease %+v", name, got)
		}
	}
}

// An older rig's lease names no machine: its process decides, however old the beat.
func TestAuditC4LeaseWithNoMachineJudgedByProcess(t *testing.T) {
	dir := t.TempDir()
	writeLease(t, dir, "chat", Holder{PID: os.Getpid(), Start: ownStart(t), Token: "x", Beat: time.Now().Add(-time.Hour)})
	var he *HeldError
	if _, err := Acquire(dir, "chat", "here"); !errors.As(err, &he) {
		t.Fatalf("err %v", err)
	}
}

// A first look at another machine's old lease refuses: this machine may just
// have woken, and the holder's next beat may be seconds away.
func TestAuditC4WatchFirstLookRefuses(t *testing.T) {
	for name, start := range map[string]uint64{"pid runs here": ownStart(t), "pid does not": ownStart(t) + 1} {
		dir := t.TempDir()
		writeLease(t, dir, "chat", Holder{PID: os.Getpid(), Start: start, Token: "x", Machine: "there", Beat: time.Now().Add(-time.Hour)})
		var he *HeldError
		if _, err := Acquire(dir, "chat", "here"); !errors.As(err, &he) {
			t.Errorf("%s: a first look took the lease: %v", name, err)
		}
		if h, _, _ := Inspect(dir, "chat", "here"); h == nil || h.Token != "x" {
			t.Errorf("%s: the lease was rewritten: %+v", name, h)
		}
	}
}
