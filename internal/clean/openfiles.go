package clean

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/proc"
)

const lsofTimeout = 30 * time.Second

// runLsof lists every open path once. Exit 1 with no output means none are
// open; any other failure is an error.
func runLsof(ctx context.Context) ([]byte, error) {
	res, err := proc.Run(ctx, proc.Options{Timeout: lsofTimeout}, "lsof", "-n", "-P", "-F", "n")
	if err == nil {
		return res.Stdout, nil
	}
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 && len(bytes.TrimSpace(res.Stdout)) == 0 {
		return nil, nil
	}
	return nil, err
}

// openGuard returns "open-files" or "open-files-unknown" for a rp path, or
// "" when it passes or the check is skipped. lsof reports kernel-resolved
// paths, so only the candidate needs symlink resolution.
func (s *sweep) openGuard(rp string) string {
	if s.in.Opts.NoOpenFiles {
		return ""
	}
	if !s.openLoaded {
		s.openLoaded = true
		out, err := s.in.Lsof(s.ctx)
		if err != nil {
			s.openUnknown = true
			s.rep.Checks.OpenFiles = "unavailable"
		}
		for _, line := range strings.Split(string(out), "\n") {
			if len(line) > 1 && line[0] == 'n' {
				s.openPaths = append(s.openPaths, strings.TrimRight(line[1:], "\r"))
			}
		}
	}
	if s.openUnknown {
		return "open-files-unknown"
	}
	for _, p := range s.openPaths {
		if within(p, rp) {
			return "open-files"
		}
	}
	return ""
}

// disposableMatcher compiles the clean.disposable entries. An entry ending in
// "/" covers that folder and everything under it; any other entry matches one
// path exactly. "*" stays within one segment.
func disposableMatcher(entries []string) func(path string) bool {
	var res []*regexp.Regexp
	for _, e := range entries {
		if e == "" {
			continue
		}
		expr := "^" + globExpr(e)
		if strings.HasSuffix(e, "/") {
			expr += ".*"
		}
		if re, err := regexp.Compile(expr + "$"); err == nil {
			res = append(res, re)
		}
	}
	return func(path string) bool {
		for _, re := range res {
			if re.MatchString(path) {
				return true
			}
		}
		return false
	}
}

func globExpr(e string) string {
	var b strings.Builder
	for _, r := range e {
		if r == '*' {
			b.WriteString("[^/]*")
		} else {
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	return b.String()
}
