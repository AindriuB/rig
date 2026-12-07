package git

import (
	"strings"
	"testing"
)

func TestHasCommit(t *testing.T) {
	r := plumbingRepo(t)
	blob, _, c := commitData(t, r, "one\n")
	sh(t, r.Dir, "update-ref", "refs/heads/main", c)
	sh(t, r.Dir, "tag", "-a", "v1", "-m", "v1", c)
	tag := sh(t, r.Dir, "rev-parse", "v1")
	absent := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, sha string
		want      bool
	}{{"commit", c, true}, {"absent", absent, false}, {"blob", blob, false}, {"annotated tag", tag, false}, {"empty", "", false}, {"option", "--all", false}} {
		got, err := r.HasCommit(ctx, tc.sha)
		if err != nil || got != tc.want {
			t.Errorf("%s: HasCommit = %v, %v; want %v, nil", tc.name, got, err, tc.want)
		}
	}
	if _, err := (Repo{Dir: t.TempDir()}).HasCommit(ctx, c); err == nil {
		t.Error("HasCommit outside a repository: want an error")
	}
}
