// Package github implements forge.Forge by running the `gh` CLI. It uses the
// login `gh auth` already holds; rig never sees a token.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/proc"
)

// Client runs gh in one repository directory.
type Client struct {
	Dir string
	// Timeout limits each call except the watch inside WaitChecks, which
	// only its context limits.
	Timeout time.Duration
	// Poll is the pause between looks at a pull request's checks.
	Poll time.Duration

	// repo is where api sends its requests, once resolve has found it.
	repo *repository
}

type repository struct{ host, owner, name string }

var _ forge.Forge = (*Client)(nil)

// New returns a client for the repository at dir ("" for the current one).
func New(dir string) *Client {
	return &Client{Dir: dir, Timeout: 60 * time.Second, Poll: 10 * time.Second}
}

const prFields = "number,url,title,state,isDraft,headRefName,headRefOid,baseRefName,mergeable,mergeCommit,statusCheckRollup"

const defaultLimit = 100

func (c *Client) gh(ctx context.Context, args ...string) (proc.Result, error) {
	return proc.Run(ctx, proc.Options{Dir: c.Dir, Timeout: c.Timeout, ScrubTokens: true}, "gh", args...)
}

// ghJSON is gh for output we decode: either variable colours it off a terminal.
func (c *Client) ghJSON(ctx context.Context, args ...string) (proc.Result, error) {
	return proc.Run(ctx, proc.Options{Dir: c.Dir, Timeout: c.Timeout, ScrubTokens: true,
		Env: []string{"GH_FORCE_TTY=", "CLICOLOR_FORCE="}}, "gh", args...)
}

// fail turns a gh failure into an error carrying the last lines gh printed.
func fail(err error, stderr ...[]byte) error {
	var ee *proc.ExitError
	if !errors.As(err, &ee) {
		return err // gh missing, or timed out
	}
	var lines []string
	for _, s := range stderr {
		for _, l := range strings.Split(strings.TrimSpace(string(s)), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
	}
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return fmt.Errorf("gh failed: %s", strings.Join(lines, " "))
}

type prJSON struct {
	Number      int    `json:"number"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	State       string `json:"state"`
	IsDraft     bool   `json:"isDraft"`
	HeadRefName string `json:"headRefName"`
	HeadRefOid  string `json:"headRefOid"`
	BaseRefName string `json:"baseRefName"`
	Mergeable   string `json:"mergeable"`
	MergeCommit *struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
	StatusCheckRollup []rollupJSON `json:"statusCheckRollup"`
}

// rollupJSON is a check run (name, status, conclusion, detailsUrl) or a
// commit status (context, state, targetUrl).
type rollupJSON struct {
	Name       string `json:"name"`
	Context    string `json:"context"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
	DetailsURL string `json:"detailsUrl"`
	TargetURL  string `json:"targetUrl"`
}

func (r rollupJSON) check() forge.Check {
	if r.Context != "" || (r.Name == "" && r.State != "") {
		return forge.Check{Name: r.Context, URL: r.TargetURL, State: outcome(r.State)}
	}
	c := forge.Check{Name: r.Name, URL: r.DetailsURL, State: forge.CheckPending}
	if r.Status == "" || r.Status == "COMPLETED" {
		c.State = outcome(r.Conclusion)
	}
	return c
}

// outcome maps a check run's conclusion or a commit status's state.
func outcome(s string) forge.CheckState {
	switch s {
	case "SUCCESS":
		return forge.CheckPass
	case "FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return forge.CheckFail
	case "CANCELLED":
		return forge.CheckCancel
	case "SKIPPED", "NEUTRAL":
		return forge.CheckSkipped
	}
	return forge.CheckPending
}

func (p prJSON) neutral() forge.PullRequest {
	pr := forge.PullRequest{
		Number: p.Number, URL: p.URL, Title: p.Title, Draft: p.IsDraft,
		Head: p.HeadRefName, HeadSHA: p.HeadRefOid, Base: p.BaseRefName,
		State: forge.StateOpen, Mergeable: forge.MergeableUnknown,
		Checks: []forge.Check{},
	}
	switch p.State {
	case "CLOSED":
		pr.State = forge.StateClosed
	case "MERGED":
		pr.State = forge.StateMerged
	}
	switch p.Mergeable {
	case "MERGEABLE":
		pr.Mergeable = forge.MergeableYes
	case "CONFLICTING":
		pr.Mergeable = forge.MergeableNo
	}
	if p.MergeCommit != nil {
		pr.MergeSHA = p.MergeCommit.Oid
	}
	for _, r := range p.StatusCheckRollup {
		pr.Checks = append(pr.Checks, r.check())
	}
	return pr
}

// ViewPR runs `gh pr view [ref] --json …`.
func (c *Client) ViewPR(ctx context.Context, ref string) (forge.PullRequest, error) {
	args := []string{"pr", "view"}
	if ref != "" {
		if strings.HasPrefix(ref, "-") {
			return forge.PullRequest{}, fmt.Errorf("invalid pull request reference %q", ref)
		}
		args = append(args, ref)
	}
	res, err := c.gh(ctx, append(args, "--json", prFields)...)
	if err != nil {
		if s := string(res.Stderr); strings.Contains(s, "no pull requests found") ||
			strings.Contains(s, "Could not resolve to a PullRequest") {
			return forge.PullRequest{}, forge.ErrNotFound
		}
		return forge.PullRequest{}, fail(err, res.Stderr)
	}
	var p prJSON
	if err := json.Unmarshal(res.Stdout, &p); err != nil {
		return forge.PullRequest{}, fmt.Errorf("gh pr view: unreadable JSON: %w", err)
	}
	return p.neutral(), nil
}

// ListPRs runs `gh pr list --json …`.
func (c *Client) ListPRs(ctx context.Context, opts forge.ListOptions) ([]forge.PullRequest, error) {
	state, limit := opts.State, opts.Limit
	if state == "" {
		state = forge.StateOpen
	}
	if limit <= 0 {
		limit = defaultLimit
	}
	args := []string{"pr", "list", "--state", string(state), "--limit", strconv.Itoa(limit)}
	if opts.Head != "" {
		args = append(args, "--head", opts.Head)
	}
	if opts.Mine {
		args = append(args, "--author", "@me")
	}
	res, err := c.gh(ctx, append(args, "--json", prFields)...)
	if err != nil {
		return nil, fail(err, res.Stderr)
	}
	var ps []prJSON
	if err := json.Unmarshal(res.Stdout, &ps); err != nil {
		return nil, fmt.Errorf("gh pr list: unreadable JSON: %w", err)
	}
	out := make([]forge.PullRequest, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.neutral())
	}
	return out, nil
}

// CreatePR runs `gh pr create --head …`. With an explicit head, gh opens the
// pull request for a branch already on GitHub and pushes nothing.
func (c *Client) CreatePR(ctx context.Context, in forge.CreatePRInput) (forge.PullRequest, error) {
	if in.Head == "" {
		return forge.PullRequest{}, errors.New("a pull request needs an explicit head branch")
	}
	args := []string{"pr", "create", "--head", in.Head, "--title", in.Title, "--body", in.Body}
	if in.Base != "" {
		args = append(args, "--base", in.Base)
	}
	if in.Draft {
		args = append(args, "--draft")
	}
	res, err := c.gh(ctx, args...)
	if err != nil {
		return forge.PullRequest{}, fail(err, res.Stderr)
	}
	// gh prints the new pull request's URL as its last line.
	lines := strings.Fields(string(res.Stdout))
	if len(lines) == 0 {
		return forge.PullRequest{}, errors.New("gh pr create printed no URL")
	}
	return c.ViewPR(ctx, lines[len(lines)-1])
}

// Checks returns the pull request's checks, from the same rollup ViewPR reads.
func (c *Client) Checks(ctx context.Context, pr int) ([]forge.Check, error) {
	p, err := c.ViewPR(ctx, strconv.Itoa(pr))
	return p.Checks, err
}

// watch runs a blocking gh command that only ctx limits.
func (c *Client) watch(ctx context.Context, args ...string) (proc.Result, error) {
	res, err := proc.Run(ctx, proc.Options{Dir: c.Dir, ScrubTokens: true}, "gh", args...)
	if errors.Is(err, proc.ErrTimeout) {
		return res, context.DeadlineExceeded
	}
	return res, err
}

// failedJobsJQ selects a run's failed job names.
const failedJobsJQ = `.jobs[] | select(.conclusion == "failure" or .conclusion == "cancelled" or .conclusion == "timed_out") | .name`

// WaitChecks blocks on `gh pr checks --watch --fail-fast` or `gh run watch`.
//
// A green watch covers only the checks that exist so far: more can be created
// as jobs end. So a pull request is green once two looks in a row, Poll apart,
// list the same rows with none pending or failed.
func (c *Client) WaitChecks(ctx context.Context, t forge.WaitTarget) (forge.WaitResult, error) {
	if t.Run != 0 {
		return c.waitRun(ctx, strconv.FormatInt(t.Run, 10))
	}
	var last []forge.Check
	lastDone := false
	for {
		res, rows, err := c.look(ctx, strconv.Itoa(t.PR))
		if err != nil || !res.Green {
			return res, err
		}
		done := !slices.ContainsFunc(rows, func(ch forge.Check) bool { return ch.State == forge.CheckPending })
		if done && lastDone && slices.Equal(rows, last) {
			return res, nil
		}
		last, lastDone = rows, done
		select {
		case <-ctx.Done():
			return forge.WaitResult{}, ctx.Err()
		case <-time.After(c.Poll):
		}
	}
}

// look watches the pull request's checks once, then lists them. A plain `gh pr
// checks` gives the verdict: gh exits 0 from the watch for a cancelled check,
// and older gh has no --json there. Green means only that the watch passed and
// no row failed.
func (c *Client) look(ctx context.Context, pr string) (forge.WaitResult, []forge.Check, error) {
	var ee *proc.ExitError
	w, werr := c.watch(ctx, "pr", "checks", pr, "--watch", "--fail-fast")
	if werr != nil && !errors.As(werr, &ee) {
		return forge.WaitResult{}, nil, werr
	}
	// An empty GH_FORCE_TTY keeps gh printing rows, not its terminal table.
	q, qerr := proc.Run(ctx, proc.Options{Dir: c.Dir, Timeout: c.Timeout, ScrubTokens: true,
		Env: []string{"GH_FORCE_TTY="}}, "gh", "pr", "checks", pr)
	if qerr != nil && !errors.As(qerr, &ee) {
		return forge.WaitResult{}, nil, qerr
	}
	rows := checkRows(q.Stdout)
	noChecks := func(stderr []byte) bool { return strings.Contains(string(stderr), "no checks reported") }
	errNoChecks := fmt.Errorf("gh failed: %w on pull request #%s", forge.ErrNoChecks, pr)
	// gh exits non-zero for failed and pending checks too: only no rows is an error.
	if qerr != nil && len(rows) == 0 {
		if noChecks(q.Stderr) {
			return forge.WaitResult{}, nil, errNoChecks
		}
		return forge.WaitResult{}, nil, fail(qerr, q.Stderr)
	}
	var failed []forge.Check
	for _, ch := range rows {
		if ch.State.Failed() {
			failed = append(failed, ch)
		}
	}
	if len(failed) > 0 {
		return forge.WaitResult{Failed: failed}, rows, nil
	}
	if werr == nil {
		return forge.WaitResult{Green: true}, rows, nil
	}
	// Checks can appear between the watch and the list.
	if noChecks(w.Stderr) {
		return forge.WaitResult{}, nil, errNoChecks
	}
	return forge.WaitResult{}, nil, fail(werr, w.Stderr)
}

// checkRows reads the rows `gh pr checks` prints off a terminal:
// name, status, elapsed, url and description, tab-separated.
func checkRows(stdout []byte) []forge.Check {
	states := map[string]forge.CheckState{
		"pass": forge.CheckPass, "fail": forge.CheckFail, "cancel": forge.CheckCancel,
		"skipping": forge.CheckSkipped, "pending": forge.CheckPending,
	}
	var out []forge.Check
	for _, line := range lines(stdout) {
		f := strings.Split(line, "\t")
		if len(f) < 4 {
			continue
		}
		if state, ok := states[f[1]]; ok {
			out = append(out, forge.Check{Name: f[0], State: state, URL: f[3]})
		}
	}
	return out
}

func (c *Client) waitRun(ctx context.Context, run string) (forge.WaitResult, error) {
	w, err := c.watch(ctx, "run", "watch", run, "--exit-status")
	if err == nil {
		return forge.WaitResult{Green: true}, nil
	}
	var ee *proc.ExitError
	if !errors.As(err, &ee) {
		return forge.WaitResult{}, err
	}
	q, qerr := c.gh(ctx, "run", "view", run, "--json", "conclusion", "--jq", ".conclusion")
	if qerr != nil {
		return forge.WaitResult{}, fail(qerr, w.Stderr, q.Stderr)
	}
	res := forge.WaitResult{Conclusion: strings.TrimSpace(string(q.Stdout))}
	switch res.Conclusion {
	case "failure", "cancelled", "timed_out", "startup_failure", "action_required":
	default:
		return forge.WaitResult{}, fail(err, w.Stderr, q.Stderr)
	}
	// The job names are detail: without them the verdict still stands.
	if j, err := c.gh(ctx, "run", "view", run, "--json", "jobs", "--jq", failedJobsJQ); err == nil {
		for _, name := range lines(j.Stdout) {
			res.Failed = append(res.Failed, forge.Check{Name: name, State: forge.CheckFail})
		}
	}
	return res, nil
}

// Runs lists the workflow runs on a commit. A workflow named by its name, not
// its file, is looked up by workflow_id: a run's own name may be its run-name.
func (c *Client) Runs(ctx context.Context, sha, workflow string) ([]forge.Run, error) {
	if workflow == "" {
		return nil, errors.New("GitHub needs --workflow <file or name> with --commit")
	}
	var v struct {
		WorkflowRuns []struct {
			ID         int64  `json:"id"`
			Path       string `json:"path"`
			Event      string `json:"event"`
			HeadBranch string `json:"head_branch"`
			WorkflowID int64  `json:"workflow_id"`
		} `json:"workflow_runs"`
	}
	if err := c.api(ctx, "actions/runs?head_sha="+sha+"&per_page=100", &v); err != nil {
		return nil, err
	}
	var names map[int64]string
	if !forge.IsWorkflowFile(workflow) && len(v.WorkflowRuns) > 0 {
		var err error
		if names, err = c.workflowNames(ctx); err != nil {
			return nil, err
		}
	}
	out := make([]forge.Run, 0, len(v.WorkflowRuns))
	for _, r := range v.WorkflowRuns {
		file, _, _ := strings.Cut(r.Path, "@")
		out = append(out, forge.Run{ID: r.ID, File: path.Base(file), Workflow: names[r.WorkflowID],
			Event: r.Event, Branch: r.HeadBranch})
	}
	return out, nil
}

// workflowNames maps every workflow's id to its name.
func (c *Client) workflowNames(ctx context.Context) (map[int64]string, error) {
	names := map[int64]string{}
	for page := 1; ; page++ {
		var v struct {
			Workflows []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"workflows"`
		}
		if err := c.api(ctx, "actions/workflows?per_page=100&page="+strconv.Itoa(page), &v); err != nil {
			return nil, err
		}
		for _, w := range v.Workflows {
			names[w.ID] = w.Name
		}
		if len(v.Workflows) < 100 {
			return names, nil
		}
	}
}

// resolve asks gh which repository it works on. `gh api` fills {owner} and
// {repo} but keeps its default host, and `repo view` ignores GH_REPO.
func (c *Client) resolve(ctx context.Context) (repository, error) {
	if c.repo != nil {
		return *c.repo, nil
	}
	args := []string{"repo", "view"}
	if r := os.Getenv("GH_REPO"); r != "" {
		args = append(args, r)
	}
	res, err := c.ghJSON(ctx, append(args, "--json", "url")...)
	if err != nil {
		return repository{}, fail(err, res.Stderr)
	}
	var v struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(res.Stdout, &v); err != nil {
		return repository{}, fmt.Errorf("gh repo view: unreadable JSON: %w", err)
	}
	u, err := url.Parse(v.URL)
	if err == nil {
		owner, name, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
		if u.Host != "" && owner != "" && name != "" {
			c.repo = &repository{host: u.Host, owner: owner, name: name}
			return *c.repo, nil
		}
	}
	return repository{}, fmt.Errorf("gh repo view: unreadable repository URL %q", v.URL)
}

// api gets an endpoint under the repository and decodes the JSON into v.
func (c *Client) api(ctx context.Context, endpoint string, v any) error {
	r, err := c.resolve(ctx)
	if err != nil {
		return err
	}
	endpoint = "repos/" + r.owner + "/" + r.name + "/" + endpoint
	res, err := c.ghJSON(ctx, "api", "--hostname", r.host, endpoint)
	if err != nil {
		return fail(err, res.Stderr)
	}
	if err := json.Unmarshal(res.Stdout, v); err != nil {
		return fmt.Errorf("gh api %s: unreadable JSON: %w", endpoint, err)
	}
	return nil
}

var jobLinkRE = regexp.MustCompile(`/actions/runs/[0-9]+/job/([0-9]+)`)

// FailedLogs returns failed-job log lines shaped like `gh run view
// --log-failed`: job<TAB>step<TAB>line.
//
// A pull request's watch stops at the first failed check while sibling jobs
// may still run, and `gh run view` serves no log until the whole run is
// complete. The jobs logs API serves a finished job's log at once, so the
// pull request path reads that, by the job id in each check's link. Checks
// with no Actions job link have no log here.
//
// A log gh cannot serve yet is not an error: the result is just empty.
func (c *Client) FailedLogs(ctx context.Context, t forge.WaitTarget, failed []forge.Check) ([]forge.LogLine, error) {
	if t.Run != 0 {
		res, err := c.gh(ctx, "run", "view", strconv.FormatInt(t.Run, 10), "--log-failed")
		if err != nil {
			return nil, nil //nolint:nilerr // no log for the run is an empty result, not an error
		}
		var out []forge.LogLine
		for _, line := range lines(res.Stdout) {
			job, _, _ := strings.Cut(line, "\t")
			out = append(out, forge.LogLine{Job: job, Text: line})
		}
		return out, nil
	}
	var out []forge.LogLine
	linked := false
	for _, ch := range failed {
		m := jobLinkRE.FindStringSubmatch(ch.URL)
		if m == nil {
			continue
		}
		linked = true
		path := "repos/{owner}/{repo}/actions/jobs/" + m[1] + "/logs"
		// gh refuses API output with terminal escapes unless told
		// otherwise; older gh has neither the check nor the flag.
		res, err := c.gh(ctx, "api", "--allow-escape-sequences", path)
		if err != nil {
			if res, err = c.gh(ctx, "api", path); err != nil {
				continue
			}
		}
		for _, line := range lines(res.Stdout) {
			out = append(out, forge.LogLine{Job: ch.Name, Text: ch.Name + "\t-\t" + line})
		}
	}
	if !linked {
		return nil, forge.ErrNoLogs
	}
	return out, nil
}

// lines splits output into lines, dropping the empty one after a final newline.
func lines(b []byte) []string {
	s := strings.TrimSuffix(string(b), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
