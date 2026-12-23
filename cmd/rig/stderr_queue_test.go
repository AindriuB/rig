package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/selfupdate"
)

func shortGrace(t *testing.T) {
	t.Helper()
	old := outputGrace
	outputGrace = 200 * time.Millisecond
	t.Cleanup(func() { outputGrace = old })
}

// AC6 (task 149)
func TestBlockedStderrFullQueueDropsNewest(t *testing.T) {
	w := newBlockedWriter()
	t.Cleanup(w.free)
	q := newOutputQueue(w, 12, func() {})
	say := func(s string) { _, _ = io.WriteString(q, s) }
	say("aaaa\n")
	await(t, w.entered, "the first write")
	say("bbbb\n")
	say("cccc\n") // over the limit
	say("d\n")    // would fit, but the gap is not yet told
	w.free()
	waitFor(t, 5*time.Second, func() bool { return strings.Contains(w.out.String(), "dropped") }, "the gap line")
	say("e\n")
	if !q.finish(context.Background(), false) {
		t.Fatal("stderr not usable")
	}
	const want = "aaaa\nbbbb\n" +
		"rig hooks deliver: 2 messages were dropped because standard error was not being read\n" +
		"e\n"
	if got := w.out.String(); got != want {
		t.Fatalf("output %q, want %q", got, want)
	}
}

// AC5 (task 149)
func TestBlockedStderrFollowStateWriteExitsTwo(t *testing.T) {
	shortGrace(t)
	e := newDeliverEnv(t, queuedHook)
	a := e.newTask("a")
	e.pass()
	e.note(a)
	e.env["USERPROFILE"] = e.env["HOME"] // homeDir reads it first on Windows
	cfg := filepath.Join(e.env["HOME"], config.Dir)
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"update":{"auto":"install"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	e.fake.fn = func(call) error {
		if calls++; calls == 1 {
			return io.ErrUnexpectedEOF // logged to the blocked stderr
		}
		breakWrites(t, e.statePath())
		return nil
	}
	w := newBlockedWriter()
	updated := make(chan struct{})
	app := e.app(io.Discard, w)
	app.exe = func() (string, error) { return filepath.Join(e.env["HOME"], "rig"), nil }
	app.stderrTTY = func() bool { return true }
	app.autoRun = func(_ context.Context, o selfupdate.AutoOptions) {
		_, _ = io.WriteString(o.Stderr, "update\n")
		close(updated)
	}
	_, done := e.start(w, app, "hooks", "deliver", "--follow")
	select {
	case code := <-done:
		if code != 2 {
			t.Fatalf("exit %d, want 2", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not return")
	}
	await(t, updated, "the update pass")
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.seen) != 1 {
		t.Fatalf("writes to the blocked stderr: %q", w.seen)
	}
	if !e.leaseGone("q") {
		t.Fatal("lease remains")
	}
}
