package git

import (
	"context"
	"errors"
	"strings"

	"github.com/AindriuB/rig/internal/proc"
)

// HasCommit reports whether sha names a commit in the object store. An absent
// object or one that is not a commit is false with no error; only a git
// failure is an error.
func (r Repo) HasCommit(ctx context.Context, sha string) (bool, error) {
	if sha == "" || strings.HasPrefix(sha, "-") {
		return false, nil
	}
	args := []string{"rev-parse", "-q", "--verify", sha + "^{commit}"}
	res, err := r.run(ctx, queryTimeout, args...)
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return false, nil
	}
	if err != nil {
		return false, wrap(args, res, err)
	}
	return true, nil
}
