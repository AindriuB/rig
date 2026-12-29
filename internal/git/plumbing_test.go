package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func plumbingRepo(t *testing.T, extra ...string) Repo {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	dir := t.TempDir()
	sh(t, dir, append([]string{"init", "-q", "-b", "main"}, extra...)...)
	return Repo{Dir: dir}
}

// commitData writes blob -> tree -> commit and returns all three ids.
func commitData(t *testing.T, r Repo, data string, parents ...string) (blob, tree, commit string) {
	t.Helper()
	var err error
	if blob, err = r.WriteBlob(ctx, []byte(data)); err != nil {
		t.Fatal(err)
	}
	if tree, err = r.MakeTree(ctx, []TreeEntry{{"100644", "blob", blob, "log.jsonl"}}); err != nil {
		t.Fatal(err)
	}
	if commit, err = r.CommitTree(ctx, tree, parents, "msg\n"); err != nil {
		t.Fatal(err)
	}
	return
}

// AC1: the calls work as argument vectors in a throwaway repository.
func TestPlumbingRoundTrip(t *testing.T) {
	r := plumbingRepo(t)
	_, _, c1 := commitData(t, r, "one\n")
	_, _, c2 := commitData(t, r, "one\ntwo\n", c1)
	if err := r.UpdateRef(ctx, "refs/rig/tasks/A", c1, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateRef(ctx, "refs/rig/tasks/B", c2, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateRef(ctx, "refs/rig/tasks/A", c2, c1); err != nil {
		t.Fatal(err)
	}
	if oid, ok, err := r.ResolveRef(ctx, "refs/rig/tasks/A"); err != nil || !ok || oid != c2 {
		t.Fatalf("ResolveRef = %q %v %v", oid, ok, err)
	}
	if _, ok, err := r.ResolveRef(ctx, "refs/rig/tasks/none"); err != nil || ok {
		t.Fatalf("missing ref: ok=%v err=%v", ok, err)
	}
	refs, err := r.ReadRefs(ctx, "refs/rig/tasks/")
	if err != nil || len(refs) != 2 || refs[0].Name != "refs/rig/tasks/A" || refs[0].OID != c2 || refs[1].Name != "refs/rig/tasks/B" {
		t.Fatalf("ReadRefs = %+v %v", refs, err)
	}
	if refs, err := r.ReadRefs(ctx, "refs/nothing/"); err != nil || len(refs) != 0 {
		t.Fatalf("empty prefix = %+v %v", refs, err)
	}
	if got := sh(t, r.Dir, "log", "-1", "--format=%an <%ae>|%cn <%ce>|%s", "refs/rig/tasks/B"); got != "rig <rig@localhost>|rig <rig@localhost>|msg" {
		t.Fatalf("identity/message = %q", got)
	}
	if got := sh(t, r.Dir, "rev-list", "--parents", "-1", c2); !strings.HasSuffix(got, c1) {
		t.Fatalf("parent missing: %q", got)
	}

	big := bytes.Repeat([]byte("x"), 300000)
	bigOID, _ := r.WriteBlob(ctx, big)
	tree, _ := r.MakeTree(ctx, []TreeEntry{{"100644", "blob", bigOID, "big"}})
	c3, _ := r.CommitTree(ctx, tree, nil, "big")
	if err := r.UpdateRef(ctx, "refs/rig/tasks/C", c3, ""); err != nil {
		t.Fatal(err)
	}
	blobs, err := r.ReadBlobs(ctx, []string{"refs/rig/tasks/A:log.jsonl", "refs/rig/tasks/A:nope", "refs/rig/tasks/C:big", "refs/rig/tasks/B:log.jsonl"})
	if err != nil || len(blobs) != 4 {
		t.Fatalf("ReadBlobs = %v %v", blobs, err)
	}
	if string(blobs[0].Data) != "one\ntwo\n" || blobs[0].Spec != "refs/rig/tasks/A:log.jsonl" || blobs[0].Missing {
		t.Fatalf("blob 0 = %+v", blobs[0])
	}
	if !blobs[1].Missing || blobs[1].Data != nil {
		t.Fatalf("blob 1 = %+v", blobs[1])
	}
	if !bytes.Equal(blobs[2].Data, big) || string(blobs[3].Data) != "one\ntwo\n" {
		t.Fatal("blob 2 or 3 wrong")
	}
	if b, err := r.ReadBlobs(ctx, nil); err != nil || b != nil {
		t.Fatalf("no specs = %v %v", b, err)
	}
	if _, err := r.ReadBlobs(ctx, []string{"a\nb"}); err == nil {
		t.Fatal("newline spec accepted")
	}
}

// AC2: a stale or wrongly-absent old gives ErrRefMoved.
func TestUpdateRefMoved(t *testing.T) {
	r := plumbingRepo(t)
	_, _, c1 := commitData(t, r, "1")
	_, _, c2 := commitData(t, r, "2", c1)
	_, _, c3 := commitData(t, r, "3", c2)
	ref := "refs/rig/tasks/X"
	if err := r.UpdateRef(ctx, ref, c1, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateRef(ctx, ref, c2, ""); !errors.Is(err, ErrRefMoved) {
		t.Fatalf("present when expected absent: %v", err)
	}
	if err := r.UpdateRef(ctx, ref, c3, c2); !errors.Is(err, ErrRefMoved) {
		t.Fatalf("stale old: %v", err)
	}
	if err := r.UpdateRef(ctx, "refs/rig/tasks/Y", c3, c2); !errors.Is(err, ErrRefMoved) {
		t.Fatalf("absent when old given: %v", err)
	}
	if oid, _, _ := r.ResolveRef(ctx, ref); oid != c1 {
		t.Fatalf("ref changed to %s", oid)
	}
	err := r.UpdateRef(ctx, "refs/rig/bad..name", c1, "")
	if err == nil || errors.Is(err, ErrRefMoved) {
		t.Fatalf("invalid ref name: %v", err)
	}
}

// AC3: none of the calls touches the index, HEAD or the working tree.
func TestPlumbingLeavesWorktreeAlone(t *testing.T) {
	r := plumbingRepo(t)
	sh(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "first")
	if err := os.WriteFile(filepath.Join(r.Dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, r.Dir, "add", "f.txt")
	snap := func() string {
		idx, _ := os.ReadFile(filepath.Join(r.Dir, ".git", "index"))
		head, _ := os.ReadFile(filepath.Join(r.Dir, ".git", "HEAD"))
		return sh(t, r.Dir, "status", "--porcelain=v1") + "|" + sh(t, r.Dir, "rev-parse", "HEAD") + "|" + string(head) + "|" + string(idx)
	}
	before := snap()
	_, _, c := commitData(t, r, "data")
	if err := r.UpdateRef(ctx, "refs/rig/tasks/Z", c, ""); err != nil {
		t.Fatal(err)
	}
	_, _ = r.ReadRefs(ctx, "refs/rig/")
	_, _ = r.ReadBlobs(ctx, []string{"refs/rig/tasks/Z:log.jsonl"})
	_, _, _ = r.ResolveRef(ctx, "refs/rig/tasks/Z")
	if snap() != before {
		t.Fatal("index, HEAD or working tree changed")
	}
}

// AC4: works in a sha256 repository.
func TestPlumbingSHA256(t *testing.T) {
	if out, err := exec.CommandContext(context.Background(), "git", "init", "-q", "--object-format=sha256", t.TempDir()).CombinedOutput(); err != nil {
		t.Skipf("git lacks sha256 support: %v %s", err, out)
	}
	r := plumbingRepo(t, "--object-format=sha256")
	blob, _, c := commitData(t, r, "sha256 data\n")
	if len(blob) != 64 || len(c) != 64 {
		t.Fatalf("expected 64-char ids, got %d and %d", len(blob), len(c))
	}
	if err := r.UpdateRef(ctx, "refs/rig/tasks/S", c, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateRef(ctx, "refs/rig/tasks/S", c, ""); !errors.Is(err, ErrRefMoved) {
		t.Fatalf("got %v", err)
	}
	b, err := r.ReadBlobs(ctx, []string{"refs/rig/tasks/S:log.jsonl"})
	if err != nil || string(b[0].Data) != "sha256 data\n" {
		t.Fatalf("ReadBlobs = %+v %v", b, err)
	}
	if refs, err := r.ReadRefs(ctx, "refs/rig/"); err != nil || len(refs) != 1 || refs[0].OID != c {
		t.Fatalf("ReadRefs = %+v %v", refs, err)
	}
}

// A user's commit.gpgSign setting must not sign or block store commits.
func TestCommitTreeIgnoresGPGSign(t *testing.T) {
	r := plumbingRepo(t)
	sh(t, r.Dir, "config", "commit.gpgsign", "true")
	sh(t, r.Dir, "config", "gpg.program", "/nonexistent/gpg")
	_, _, c := commitData(t, r, "x\n")
	out, err := exec.CommandContext(context.Background(), "git", "-C", r.Dir, "cat-file", "commit", c).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if strings.Contains(string(out), "gpgsig") {
		t.Fatalf("commit is signed:\n%s", out)
	}
}

// blobSpec stores n bytes of fill and returns the spec that reads them back.
func blobSpec(t *testing.T, r Repo, name string, fill byte, n int) (string, []byte) {
	t.Helper()
	data := bytes.Repeat([]byte{fill}, n)
	oid, err := r.WriteBlob(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := r.MakeTree(ctx, []TreeEntry{{"100644", "blob", oid, name}})
	if err != nil {
		t.Fatal(err)
	}
	return tree + ":" + name, data
}

func readsBack(t *testing.T, r Repo, specs []string, want [][]byte) {
	t.Helper()
	blobs, err := r.ReadBlobs(ctx, specs)
	if err != nil || len(blobs) != len(specs) {
		t.Fatalf("ReadBlobs: %d blobs, %v", len(blobs), err)
	}
	for i, b := range blobs {
		if b.Spec != specs[i] || !bytes.Equal(b.Data, want[i]) {
			t.Fatalf("blob %d: spec %q, %d bytes", i, b.Spec, len(b.Data))
		}
	}
}

func TestAuditB2ReadBlobsTotalOverOutputCap(t *testing.T) {
	r := plumbingRepo(t)
	a, ad := blobSpec(t, r, "a", 'a', 33<<20)
	b, bd := blobSpec(t, r, "b", 'b', 33<<20)
	c, cd := blobSpec(t, r, "c", 'c', 3)
	readsBack(t, r, []string{a, b, c}, [][]byte{ad, bd, cd})
}

func TestAuditB2ReadBlobsOneBlobOverOutputCap(t *testing.T) {
	r := plumbingRepo(t)
	a, ad := blobSpec(t, r, "a", 'a', 65<<20)
	b, bd := blobSpec(t, r, "b", 'b', 3)
	readsBack(t, r, []string{a, b}, [][]byte{ad, bd})
}

func TestReadBlobsStartsOneProcess(t *testing.T) {
	r := plumbingRepo(t)
	a, ad := blobSpec(t, r, "a", 'a', 3)
	b, bd := blobSpec(t, r, "b", 'b', 3)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	readsBack(t, r, []string{a, b}, [][]byte{ad, bd})
	log, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "built-in: git"); n != 1 {
		t.Fatalf("%d git processes:\n%s", n, log)
	}
}

// Each ref resolves as ResolveRef resolves it, in one process.
func TestResolveRefs(t *testing.T) {
	r := plumbingRepo(t)
	_, _, c := commitData(t, r, "one\n")
	for _, ref := range []string{"refs/heads/main", "refs/heads/task/Foo"} {
		if err := r.UpdateRef(ctx, ref, c, ""); err != nil {
			t.Fatal(err)
		}
	}
	// task/foo is found only on a case-insensitive disk; both ways must agree.
	refs := []string{"refs/heads/main", "refs/heads/task/Foo", "refs/heads/task/foo",
		"refs/heads/none", "refs/heads/with space", "refs/heads/a\nb"}
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	got, err := r.ResolveRefs(ctx, refs)
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "built-in: git"); n != 1 {
		t.Fatalf("%d git processes:\n%s", n, log)
	}
	for _, ref := range refs[:len(refs)-1] {
		want, _, err := r.ResolveRef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		if got[ref] != want {
			t.Errorf("%q = %q, ResolveRef gives %q", ref, got[ref], want)
		}
	}
	if got["refs/heads/main"] != c || got["refs/heads/a\nb"] != "" {
		t.Errorf("heads = %q", got)
	}

	// No names, no process.
	if err := os.Remove(trace); err != nil {
		t.Fatal(err)
	}
	if got, err := r.ResolveRefs(ctx, []string{"refs/heads/a\nb"}); err != nil || len(got) != 0 {
		t.Fatalf("got %q, %v", got, err)
	}
	if log, err := os.ReadFile(trace); err == nil {
		t.Fatalf("a process was started:\n%s", log)
	}

	// git failing is an error.
	if _, err := (Repo{Dir: t.TempDir()}).ResolveRefs(ctx, []string{"refs/heads/main"}); err == nil {
		t.Fatal("outside a repository: want an error")
	}
}
