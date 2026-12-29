package repos

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRecord(t *testing.T) {
	rigDir := filepath.Join(t.TempDir(), ".rig")
	const commonDir = "/a/repo/.git"
	// The first 16 hex characters of the SHA-256 of commonDir.
	path := filepath.Join(rigDir, "repos", "cde5d4f45a09d443")

	if err := Record(rigDir, commonDir); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != `{"v":1,"commonDir":"/a/repo/.git"}`+"\n" {
		t.Fatalf("record %q, %v", got, err)
	}
	// Windows has no such modes.
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{rigDir: 0o700, filepath.Dir(path): 0o700, path: 0o600} {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
				t.Fatalf("%s: %v, %v, want %o", p, fi.Mode().Perm(), err, want)
			}
		}
	}

	if err := os.WriteFile(path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Record(rigDir, commonDir); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "other" {
		t.Fatalf("existing record became %q, %v", got, err)
	}
	if left, err := os.ReadDir(filepath.Dir(path)); err != nil || len(left) != 1 {
		t.Fatalf("repos holds %v, %v, want the record alone", left, err)
	}
}
