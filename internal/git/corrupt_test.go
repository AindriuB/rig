package git

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/proc"
)

// cutObject keeps the first half of the loose object oid.
func cutObject(t *testing.T, r Repo, oid string) {
	t.Helper()
	path := filepath.Join(r.Dir, ".git", "objects", oid[:2], oid[2:])
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b[:len(b)/2], 0o644); err != nil {
		t.Fatal(err)
	}
}

// corruptBlob stores a blob, cuts it short and returns its id.
func corruptBlob(t *testing.T, r Repo, data []byte) string {
	t.Helper()
	oid, err := r.WriteBlob(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	cutObject(t, r, oid)
	return oid
}

func TestReadBlobsReadsPastCorruptObjects(t *testing.T) {
	r := plumbingRepo(t)
	a, ad := blobSpec(t, r, "a", 'a', 3)
	b, bd := blobSpec(t, r, "b", 'b', 300000)
	c, cd := blobSpec(t, r, "c", 'c', 5)
	// Too large to fail before git has written part of it.
	big := make([]byte, 300000)
	for i := range big {
		big[i] = byte(rand.IntN(256))
	}
	stream := corruptBlob(t, r, big)
	_, _, commit := commitData(t, r, "x\n")
	cutObject(t, r, commit)

	specs := []string{stream, a, b, commit + ":log.jsonl", "none:nope", c, stream}
	want := [][]byte{nil, ad, bd, nil, nil, cd, nil}
	blobs, err := r.ReadBlobs(ctx, specs)
	if err != nil || len(blobs) != len(specs) {
		t.Fatalf("ReadBlobs: %d blobs, %v", len(blobs), err)
	}
	for i, got := range blobs {
		corrupt := i == 0 || i == 3 || i == 6
		if got.Spec != specs[i] || !bytes.Equal(got.Data, want[i]) {
			t.Fatalf("blob %d: spec %q, %d bytes", i, got.Spec, len(got.Data))
		}
		if got.Missing != (corrupt || i == 4) || (got.Err != nil) != corrupt {
			t.Fatalf("blob %d: missing %v, err %v", i, got.Missing, got.Err)
		}
	}
	if msg := blobs[0].Err.Error(); !strings.Contains(msg, stream) {
		t.Fatalf("err does not name the object: %s", msg)
	}
}

func TestReadBlobsStopsAfterSixteenCorruptObjects(t *testing.T) {
	r := plumbingRepo(t)
	var specs []string
	for i := range 17 {
		specs = append(specs, corruptBlob(t, r, []byte("blob number "+strconv.Itoa(i)+"\n")))
	}
	good, data := blobSpec(t, r, "good", 'g', 3)

	blobs, err := r.ReadBlobs(ctx, append(specs[:16:16], good))
	if err != nil || len(blobs) != 17 || blobs[15].Err == nil || !bytes.Equal(blobs[16].Data, data) {
		t.Fatalf("16 corrupt: %d blobs, %v", len(blobs), err)
	}
	if blobs, err := r.ReadBlobs(ctx, append(specs, good)); err == nil || blobs != nil {
		t.Fatalf("17 corrupt: %d blobs, %v", len(blobs), err)
	}
}

func TestReadBlobsOtherFailureIsAnError(t *testing.T) {
	plumbingRepo(t) // isolates git config
	blobs, err := Repo{Dir: t.TempDir()}.ReadBlobs(ctx, []string{"HEAD:a", "HEAD:b"})
	if err == nil || blobs != nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("ReadBlobs = %v, %v", blobs, err)
	}
}

func TestReadBlobsCancelledIsAnError(t *testing.T) {
	r := plumbingRepo(t)
	spec, _ := blobSpec(t, r, "a", 'a', 3)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	blobs, err := r.ReadBlobs(cancelled, []string{spec})
	if !errors.Is(err, context.Canceled) || blobs != nil {
		t.Fatalf("ReadBlobs = %v, %v", blobs, err)
	}
}

// Failures real git cannot be made to produce on demand.
func TestCorruptObjectNeedsCodeAndMessage(t *testing.T) {
	exit := func(code int) error { return &proc.ExitError{Name: "git", Code: code} }
	loose := "fatal: loose object 0123 (stored in .git/objects/01/23) is corrupt\n"
	cases := []struct {
		name   string
		stderr string
		err    error
		want   bool
	}{
		{"corrupt", "error: inflate\n" + loose, exit(128), true},
		{"stream", "fatal: unable to stream 0123 to stdout\n", exit(128), true},
		{"other code", loose, exit(1), false},
		{"other message", "fatal: out of memory\n", exit(128), false},
		{"corrupt line not last", loose + "fatal: out of memory\n", exit(128), false},
		{"no message", "", exit(128), false},
		{"timeout", loose, proc.ErrTimeout, false},
		{"cancelled", loose, context.Canceled, false},
	}
	for _, tc := range cases {
		if got := corruptObject(proc.Result{Stderr: []byte(tc.stderr)}, tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
