package git

import (
	"slices"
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

func TestCommitsWithPrefix(t *testing.T) {
	r := plumbingRepo(t)
	blob, tree, c := commitData(t, r, "one\n")
	for name, tc := range map[string]struct {
		prefix string
		want   []string
	}{
		"commit":       {c[:8], []string{c}},
		"upper case":   {strings.ToUpper(c[:8]), []string{c}},
		"full id":      {c, []string{c}},
		"blob":         {blob, nil},
		"tree":         {tree, nil},
		"nothing fits": {strings.Repeat("a", 40), nil},
	} {
		got, err := r.CommitsWithPrefix(ctx, tc.prefix)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: CommitsWithPrefix(%q) = %v, %v; want %v, nil", name, tc.prefix, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "abc", "main", "--all", c[:8] + "^"} {
		if got, err := r.CommitsWithPrefix(ctx, bad); err == nil {
			t.Errorf("CommitsWithPrefix(%q) = %v, want an error", bad, got)
		}
	}
	if _, err := (Repo{Dir: t.TempDir()}).CommitsWithPrefix(ctx, c[:8]); err == nil {
		t.Error("CommitsWithPrefix outside a repository: want an error")
	}
}
