package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/git"
)

const (
	waitUsage = "usage: rig pr wait <pr-number | --run <run-id> | --commit <rev> " +
		"[--workflow <file or name>] [--event <event>] [--branch <name>]> [--repo <dir>]"
	tailLines       = 40
	defaultWaitSecs = 3600
	logTimeout      = 2 * time.Minute
	noChecksGrace   = 3 * time.Minute
	noChecksPause   = 10 * time.Second
)

// prWait implements `rig pr wait`, which blocks until a pull request's checks
// or one CI run finish. --commit names the run by its commit. It keeps the contract of an earlier ci-wait.sh script, down to
// the "ci-wait:" prefix on errors, because callers read both.
//
// Exit 0: green, and one line of output. Exit 1: red; the failed check or job
// names, then a 40-line log tail. Exit 2: usage error, forge error, no checks
// or run after the grace, or timeout (CI_WAIT_TIMEOUT seconds, default 3600).
func (a *app) prWait(ctx context.Context, args []string) int {
	die := func(format string, v ...any) int {
		_, _ = fmt.Fprintf(a.stderr, "ci-wait: %s\n", fmt.Sprintf(format, v...))
		return 2
	}
	fs := newFlags()
	run, repo := fs.str("--run"), fs.str("--repo")
	commit, workflow := fs.str("--commit"), fs.str("--workflow")
	event, branch := fs.str("--event"), fs.str("--branch")
	pos, err := fs.parse(args)
	targets := len(pos)
	for _, v := range []string{*run, *commit} {
		if v != "" {
			targets++
		}
	}
	if err != nil || targets != 1 || (*commit == "" && *workflow+*event+*branch != "") {
		return die("%s", waitUsage)
	}
	var target forge.WaitTarget
	var what string
	switch {
	case *commit != "":
	case *run != "":
		if target.Run, err = parseID(*run); err != nil {
			return die("not a number: %s", *run)
		}
		what = "run " + *run
	default:
		n, err := parseID(pos[0])
		if err != nil || n > 1<<31-1 {
			return die("not a number: %s", pos[0])
		}
		target.PR = int(n)
		what = "PR #" + pos[0]
	}
	secs := defaultWaitSecs
	if v := a.getenv("CI_WAIT_TIMEOUT"); v != "" {
		n, err := parseID(v)
		if err != nil || n > 1<<31-1 {
			return die("CI_WAIT_TIMEOUT must be a positive number of seconds")
		}
		secs = int(n)
	}
	dir, err := a.repoDir(*repo)
	if err != nil {
		return die("%v", err)
	}
	var sha string
	if *commit != "" {
		if sha, err = fullCommit(ctx, dir, *commit); err != nil {
			return die("%v", err)
		}
	}
	f, err := a.forge(ctx, dir)
	if err != nil {
		return die("%v", err)
	}

	wctx, cancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second)
	defer cancel()
	// A new pull request may have no checks yet: look again for a while.
	grace, pause := a.noChecksTimes()
	var first time.Time
	var res forge.WaitResult
	if sha != "" {
		// Once found, the run is waited on as --run would be.
		filter := forge.RunFilter{Workflow: *workflow, Event: *event, Branch: *branch}
		var runs []forge.Run
		for {
			if runs, err = f.Runs(wctx, sha, *workflow); err != nil {
				break
			}
			if r, ok := forge.MatchRun(runs, filter); ok {
				target.Run, what = r.ID, "run "+strconv.FormatInt(r.ID, 10)
				break
			}
			if first.IsZero() {
				first = time.Now()
			} else if time.Since(first) >= grace {
				return die("%s", noRun(filter, sha, grace, runs))
			}
			select {
			case <-wctx.Done():
			case <-time.After(pause):
				continue
			}
			err = wctx.Err()
			break
		}
		if target.Run == 0 {
			// GitHub refuses a missing workflow, so none means GitLab.
			what = cmp.Or(*workflow, "pipeline") + " on " + sha[:7]
		}
	}
	// A commit with no run found has nothing to wait on.
	for sha == "" || target.Run != 0 {
		res, err = f.WaitChecks(wctx, target)
		if target.PR == 0 || !errors.Is(err, forge.ErrNoChecks) {
			break
		}
		if first.IsZero() {
			first = time.Now()
		} else if time.Since(first) >= grace {
			return die("no checks appeared on %s after waiting %s", what, grace)
		}
		select {
		case <-wctx.Done():
		case <-time.After(pause):
			continue
		}
		err = wctx.Err()
		break
	}
	// A query the deadline cut short may not say so itself.
	if errors.Is(err, context.DeadlineExceeded) || (err != nil && errors.Is(wctx.Err(), context.DeadlineExceeded)) {
		return die("timed out after %ds waiting on %s", secs, what)
	}
	if err != nil {
		return die("%v", err)
	}
	if res.Green {
		_, _ = fmt.Fprintf(a.stdout, "CI green: %s\n", what)
		return 0
	}

	if target.Run != 0 {
		_, _ = fmt.Fprintf(a.stdout, "CI red: %s (%s)\nFailed jobs:\n", what, res.Conclusion)
	} else {
		_, _ = fmt.Fprintf(a.stdout, "CI red: %s\nFailed checks:\n", what)
	}
	for _, c := range res.Failed {
		_, _ = fmt.Fprintf(a.stdout, "  %s\n", c.Name)
	}
	lctx, cancel := context.WithTimeout(ctx, logTimeout)
	defer cancel()
	logs, err := f.FailedLogs(lctx, target, res.Failed)
	if errors.Is(err, forge.ErrNoLogs) {
		return 1 // checks from an outside provider: there is no log to show
	}
	_, _ = fmt.Fprintln(a.stdout, "--- log tail ---")
	tail := logTail(logs)
	if err != nil || len(tail) == 0 {
		tail = []string{"(no failed-job log available from gh yet)"}
	}
	_, _ = fmt.Fprintln(a.stdout, strings.Join(tail, "\n"))
	return 1
}

var fullIDRE = regexp.MustCompile(`^(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

// fullCommit is the full id of the commit rev names. A full id this repository
// does not know may not be fetched yet, so it is used as given.
func fullCommit(ctx context.Context, dir, rev string) (string, error) {
	oid, ok, err := git.Repo{Dir: dir}.CommitOf(ctx, rev)
	switch {
	case ok:
		return oid, nil
	case fullIDRE.MatchString(rev):
		return strings.ToLower(rev), nil
	case err != nil:
		return "", err
	}
	return "", fmt.Errorf("no such commit: %s", rev)
}

// noRun says that no run matched, and what else ran on the commit.
func noRun(f forge.RunFilter, sha string, grace time.Duration, runs []forge.Run) string {
	subject := "pipeline"
	if f.Workflow != "" {
		subject = "run of " + f.Workflow
	}
	var narrowed []string
	if f.Event != "" {
		narrowed = append(narrowed, "event "+f.Event)
	}
	if f.Branch != "" {
		narrowed = append(narrowed, "branch "+f.Branch)
	}
	if len(narrowed) > 0 {
		subject += " (" + strings.Join(narrowed, ", ") + ")"
	}
	there := make([]string, 0, len(runs))
	for _, r := range runs {
		s := cmp.Or(r.File, "pipeline")
		if len(narrowed) > 0 {
			s += " " + r.Event + " " + r.Branch
		}
		there = append(there, s)
	}
	slices.Sort(there)
	msg := fmt.Sprintf("no %s appeared on %s after waiting %s", subject, sha[:7], grace)
	if len(there) > 0 {
		msg += " (runs there: " + strings.Join(slices.Compact(there), ", ") + ")"
	}
	return msg
}

// noChecksTimes is how long to wait for checks or a run to appear, and how often to look.
func (a *app) noChecksTimes() (grace, pause time.Duration) {
	return cmp.Or(a.waitGrace, noChecksGrace), cmp.Or(a.waitPause, noChecksPause)
}

// parseID reads a positive decimal number: digits only, no sign.
func parseID(s string) (int64, error) {
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n == 0 {
		return 0, errors.New("not a positive number")
	}
	return n, nil
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// logTail picks at most 40 lines from failed-job logs. The 40 are shared out
// between the failed jobs: a plain tail would show only the last job, often a
// gate job that only says another one failed. Each job's share ends at its
// last `##[error]` line, not at the post-job cleanup that follows it.
// Terminal escapes and carriage returns are stripped.
func logTail(logs []forge.LogLine) []string {
	var order []string
	byJob := map[string][]string{}
	lastErr := map[string]int{}
	for _, l := range logs {
		text := strings.TrimSuffix(ansiRE.ReplaceAllString(l.Text, ""), "\r")
		if _, seen := byJob[l.Job]; !seen {
			order = append(order, l.Job)
		}
		byJob[l.Job] = append(byJob[l.Job], text)
		if strings.Contains(text, "##[error]") {
			lastErr[l.Job] = len(byJob[l.Job])
		}
	}
	if len(order) == 0 {
		return nil
	}
	per := max(tailLines/len(order), 1)
	var out []string
	for _, job := range order {
		lines := byJob[job]
		to := len(lines)
		if e, ok := lastErr[job]; ok {
			to = e
		}
		out = append(out, lines[max(to-per, 0):to]...)
	}
	if len(out) > tailLines {
		out = out[:tailLines]
	}
	return out
}
