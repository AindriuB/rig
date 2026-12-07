package git

import (
	"context"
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
