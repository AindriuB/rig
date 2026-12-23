package git

import (
	"context"
	"fmt"
	"strings"
)

// HasCommit reports whether sha names a commit in the object store. An absent
// object or one that is not a commit is false with no error; only a git
// failure is an error.
func (r Repo) HasCommit(ctx context.Context, sha string) (bool, error) {
	if sha == "" || strings.HasPrefix(sha, "-") {
		return false, nil
	}
	// Peeling an annotated tag yields its commit, so require the id to be one.
	oid, ok, err := r.CommitOf(ctx, sha)
	return ok && oid == sha, err
}

// CommitsWithPrefix returns the full ids of the commits whose ids start with
// prefix, 4 or more hex characters in either case. rev-parse also lists blobs,
// trees and tag objects, so their types are read.
func (r Repo) CommitsWithPrefix(ctx context.Context, prefix string) ([]string, error) {
	p := strings.ToLower(prefix)
	// git lists nothing, without an error, for a shorter prefix.
	if len(p) < 4 || strings.Trim(p, "0123456789abcdef") != "" {
		return nil, fmt.Errorf("git rev-parse: invalid object id prefix %q", prefix)
	}
	ids, err := r.out(ctx, "rev-parse", "--disambiguate="+p)
	if err != nil || ids == "" {
		return nil, err
	}
	types, err := r.outIn(ctx, []byte(ids+"\n"), nil, "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	var commits []string
	for _, line := range strings.Split(types, "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[1] == "commit" {
			commits = append(commits, f[0])
		}
	}
	return commits, nil
}
