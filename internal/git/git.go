// Package git wraps the handful of git calls rig makes. Every call is an
// argument vector run through proc; none goes through a shell.
package git

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/proc"
)

// Repo is a working tree, or a directory inside one. GitDir, when set, names a
// git directory to use instead: safe.bareRepository=explicit refuses a bare one
// that the command does not name.
type Repo struct {
	Dir    string
	GitDir string
}

const (
	queryTimeout = 30 * time.Second
	pushTimeout  = 5 * time.Minute
)

// env keeps git's messages parseable and stops it prompting for credentials,
// which would hang a caller that has no terminal.
var env = []string{"LC_ALL=C", "GIT_TERMINAL_PROMPT=0"}

func (r Repo) run(ctx context.Context, timeout time.Duration, args ...string) (proc.Result, error) {
	return r.runWith(ctx, proc.Options{Env: env, Timeout: timeout}, args...)
}

func (r Repo) runWith(ctx context.Context, o proc.Options, args ...string) (proc.Result, error) {
	full := args
	switch {
	case r.GitDir != "":
		full = append([]string{"--git-dir=" + r.GitDir}, args...)
	case r.Dir != "":
		full = append([]string{"-C", r.Dir}, args...)
	}
	return proc.Run(ctx, o, "git", full...)
}

func (r Repo) out(ctx context.Context, args ...string) (string, error) {
	res, err := r.run(ctx, queryTimeout, args...)
	if err != nil {
		return "", wrap(args, res, err)
	}
	return strings.TrimRight(string(res.Stdout), "\r\n"), nil
}

func wrap(args []string, res proc.Result, err error) error {
	if msg := lastLine(res.Stderr); msg != "" {
		return fmt.Errorf("git %s: %s: %w", args[0], msg, err)
	}
	return fmt.Errorf("git %s: %w", args[0], err)
}

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// TopLevel is the root of the working tree.
func (r Repo) TopLevel(ctx context.Context) (string, error) {
	return r.out(ctx, "rev-parse", "--show-toplevel")
}

// CommonDir is the absolute path of the git directory shared by every
// worktree of the repository.
func (r Repo) CommonDir(ctx context.Context) (string, error) {
	return r.out(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

// CurrentBranch is the checked-out branch, or "" on a detached HEAD.
func (r Repo) CurrentBranch(ctx context.Context) (string, error) {
	res, err := r.run(ctx, queryTimeout, "symbolic-ref", "--quiet", "--short", "HEAD")
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return "", nil
	}
	if err != nil {
		return "", wrap([]string{"symbolic-ref"}, res, err)
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// BranchExists reports whether refs/heads/<branch> exists.
func (r Repo) BranchExists(ctx context.Context, branch string) (bool, error) {
	res, err := r.run(ctx, queryTimeout, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return false, nil
	}
	if err != nil {
		return false, wrap([]string{"show-ref"}, res, err)
	}
	return true, nil
}

// Branches lists local branch names matching a for-each-ref pattern below
// refs/heads/, for example "task/07-*".
func (r Repo) Branches(ctx context.Context, pattern string) ([]string, error) {
	out, err := r.out(ctx, "for-each-ref", "--format=%(refname:short)", "refs/heads/"+pattern)
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

// RemoteURL is the fetch URL of a remote.
func (r Repo) RemoteURL(ctx context.Context, remote string) (string, error) {
	return r.out(ctx, "remote", "get-url", "--", remote)
}

// UserName is git's user.name for the repository. It is an error when
// user.name is not set.
func (r Repo) UserName(ctx context.Context) (string, error) {
	return r.out(ctx, "config", "user.name")
}

// DefaultBranch is origin's HEAD branch, falling back to the first of main,
// master, trunk and develop that exists locally. It is "" when none does.
func (r Repo) DefaultBranch(ctx context.Context) (string, error) {
	res, err := r.run(ctx, queryTimeout, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	if err == nil {
		if b := strings.TrimPrefix(strings.TrimSpace(string(res.Stdout)), "origin/"); b != "" {
			return b, nil
		}
	}
	for _, c := range []string{"main", "master", "trunk", "develop"} {
		ok, err := r.BranchExists(ctx, c)
		if err != nil {
			return "", err
		}
		if ok {
			return c, nil
		}
	}
	return "", nil
}

// Worktree is one entry of `git worktree list`.
type Worktree struct {
	Path     string
	Head     string
	Branch   string // short name; "" when detached or bare
	Bare     bool
	Detached bool
	// Locked and Prunable come with the optional reason git prints after them.
	Locked         bool
	LockedReason   string
	Prunable       bool
	PrunableReason string
}

// Worktrees lists the repository's worktrees, the main one first.
func (r Repo) Worktrees(ctx context.Context) ([]Worktree, error) {
	out, err := r.out(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parseWorktrees(out), nil
}

func parseWorktrees(out string) []Worktree {
	var wts []Worktree
	var cur *Worktree
	for _, line := range strings.Split(out, "\n") {
		key, val, _ := strings.Cut(line, " ")
		switch key {
		case "worktree":
			wts = append(wts, Worktree{Path: val})
			cur = &wts[len(wts)-1]
		case "HEAD":
			if cur != nil {
				cur.Head = val
			}
		case "branch":
			if cur != nil {
				cur.Branch = strings.TrimPrefix(val, "refs/heads/")
			}
		case "bare":
			if cur != nil {
				cur.Bare = true
			}
		case "detached":
			if cur != nil {
				cur.Detached = true
			}
		case "locked":
			if cur != nil {
				cur.Locked, cur.LockedReason = true, val
			}
		case "prunable":
			if cur != nil {
				cur.Prunable, cur.PrunableReason = true, val
			}
		}
	}
	return wts
}

// DirtyCount is the number of changed or untracked paths in the working tree.
func (r Repo) DirtyCount(ctx context.Context) (int, error) {
	out, err := r.out(ctx, "status", "--porcelain")
	if err != nil || out == "" {
		return 0, err
	}
	return len(strings.Split(out, "\n")), nil
}

// DirtyCountAll is DirtyCount with --untracked-files=all, so a repository
// that sets status.showUntrackedFiles=no still counts its untracked files.
func (r Repo) DirtyCountAll(ctx context.Context) (int, error) {
	out, err := r.out(ctx, "status", "--porcelain", "--untracked-files=all")
	if err != nil || out == "" {
		return 0, err
	}
	return len(strings.Split(out, "\n")), nil
}

// IgnoredPaths lists the ignored paths of the working tree; a wholly ignored
// folder is one entry ending in "/".
func (r Repo) IgnoredPaths(ctx context.Context) ([]string, error) {
	// -z: without it git quotes non-ASCII and control characters in names.
	args := []string{"ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory"}
	res, err := r.run(ctx, queryTimeout, args...)
	if err != nil {
		return nil, wrap(args, res, err)
	}
	var paths []string
	for _, p := range strings.Split(string(res.Stdout), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// CheckIgnored reports whether git ignores path. Exit 1 means not ignored;
// any other failure is an error.
func (r Repo) CheckIgnored(ctx context.Context, path string) (bool, error) {
	args := []string{"check-ignore", "--quiet", "--", path}
	res, err := r.run(ctx, queryTimeout, args...)
	if err == nil {
		return true, nil
	}
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return false, nil
	}
	return false, wrap(args, res, err)
}

// Operation names an operation in progress in this working tree, or "" when
// there is none: merge, cherry-pick, revert, rebase, bisect or sequencer.
// GitPath resolves per worktree, so a linked worktree reports its own.
func (r Repo) Operation(ctx context.Context) (string, error) {
	for _, p := range []struct{ path, name string }{
		{"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"},
		{"rebase-merge", "rebase"}, {"rebase-apply", "rebase"},
		{"BISECT_LOG", "bisect"}, {"sequencer", "sequencer"},
	} {
		path, err := r.GitPath(ctx, p.path)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(path); err == nil {
			return p.name, nil
		}
	}
	return "", nil
}

// TrackedDirty reports whether a tracked file has uncommitted changes.
// Untracked files do not count.
func (r Repo) TrackedDirty(ctx context.Context) (bool, error) {
	out, err := r.out(ctx, "status", "--porcelain", "--untracked-files=no")
	return out != "", err
}

// GitPath resolves a path inside the repository's git directory (for example
// MERGE_HEAD) to an absolute path, as rev-parse --git-path does.
func (r Repo) GitPath(ctx context.Context, name string) (string, error) {
	p, err := r.out(ctx, "rev-parse", "--git-path", name)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Dir, filepath.FromSlash(p))
	}
	return p, nil
}

// AheadBehind counts the commits ref has that base lacks, and the reverse.
func (r Repo) AheadBehind(ctx context.Context, base, ref string) (ahead, behind int, err error) {
	out, err := r.out(ctx, "rev-list", "--left-right", "--count", base+"..."+ref, "--")
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return 0, 0, fmt.Errorf("git rev-list: unexpected output %q", out)
	}
	behind, err1 := strconv.Atoi(f[0])
	ahead, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("git rev-list: unexpected output %q", out)
	}
	return ahead, behind, nil
}

// Conflicts reports whether merging ref into base would conflict. It writes
// nothing to the working tree or the index.
func (r Repo) Conflicts(ctx context.Context, base, ref string) (bool, error) {
	args := []string{"merge-tree", "--write-tree", "--name-only", base, ref}
	res, err := r.run(ctx, queryTimeout, args...)
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return true, nil
	}
	if err != nil {
		return false, wrap(args, res, err)
	}
	return false, nil
}

// plainBranchRE is the alphabet Push accepts in a branch name.
var plainBranchRE = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// ErrRejected reports a push the remote, or a local hook, turned down.
var ErrRejected = errors.New("push rejected")

// ErrNoRemote and ErrNoURL are PushURLs' answers for a remote git cannot push to.
var (
	ErrNoRemote = errors.New("no such remote")
	ErrNoURL    = errors.New("remote has no URL")
	// ErrLineBreak is a url with a line break, ErrPushLineBreak a pushurl.
	ErrLineBreak     = errors.New("remote address has a line break")
	ErrPushLineBreak = fmt.Errorf("push %w", ErrLineBreak)
	// ErrRemoteGroup: git would push to the group instead of the remote.
	ErrRemoteGroup = errors.New("a group of remotes has the remote's name")
)

// PushURLs is where `git push <remote>` would send.
func (r Repo) PushURLs(ctx context.Context, remote string) ([]string, error) {
	configured, err := r.configuredURL(ctx, remote)
	if err != nil {
		return nil, err
	}
	res, err := r.run(ctx, queryTimeout, "remote", "get-url", "--push", "--all", "--", remote)
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 2 {
		if !configured {
			return nil, ErrNoRemote
		}
		return r.outsidePushURLs(ctx, remote)
	}
	if err != nil {
		return nil, cannotRead(remote, res, err)
	}
	// One newline only: an empty last address has to stay.
	urls := strings.Split(strings.TrimSuffix(string(res.Stdout), "\n"), "\n")
	for i := range urls {
		urls[i] = strings.TrimSuffix(urls[i], "\r")
	}
	return pushable(remote, urls)
}

// configuredURL reports whether any git config gives remote an address. It
// refuses a group of remotes of that name, and then an address with a line
// break: get-url's answers are read line by line.
func (r Repo) configuredURL(ctx context.Context, remote string) (bool, error) {
	name := regexp.QuoteMeta(remote)
	key := `^(remote\.` + name + `\.(url|pushurl)|remotes\.` + name + `)$`
	// GIT_CONFIG changes the file `git config` reads, and nothing for a push.
	o := without(proc.Options{Env: env, Timeout: queryTimeout}, "GIT_CONFIG")
	res, err := r.runWith(ctx, o, "config", "-z", "--get-regexp", key)
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return false, nil
	}
	if err != nil {
		return false, cannotRead(remote, res, err)
	}
	entries := strings.Split(string(res.Stdout), "\x00")
	for _, entry := range entries {
		if name, _, _ := strings.Cut(entry, "\n"); name == "remotes."+remote {
			return false, ErrRemoteGroup
		}
	}
	for _, entry := range entries {
		// A key with no value has no line feed after it.
		name, value, _ := strings.Cut(entry, "\n")
		if !strings.ContainsAny(value, "\r\n") {
			continue
		}
		if strings.HasSuffix(name, ".pushurl") {
			return false, ErrPushLineBreak
		}
		return false, ErrLineBreak
	}
	return true, nil
}

// pushable refuses a remote with no address, or with one git would take for a
// folder: an empty one, or the remote's name, which git also answers for none.
func pushable(remote string, urls []string) ([]string, error) {
	noURL := func(u string) bool { return u == "" || u == remote }
	if len(urls) == 0 || slices.ContainsFunc(urls, noURL) {
		return nil, ErrNoURL
	}
	return urls, nil
}

// outsidePushURLs answers for a remote that get-url denies and a config does
// set, so the user's or the system's: `remote -v` gives the URLs git really
// pushes to, rewrites applied.
func (r Repo) outsidePushURLs(ctx context.Context, remote string) ([]string, error) {
	res, err := r.run(ctx, queryTimeout, "remote", "-v")
	if err != nil {
		return nil, cannotRead(remote, res, err)
	}
	var urls []string
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		name, u, _ := strings.Cut(strings.TrimSuffix(l, "\r"), "\t")
		if u, ok := strings.CutSuffix(u, " (push)"); ok && name == remote {
			urls = append(urls, u)
		}
	}
	return pushable(remote, urls)
}

func cannotRead(remote string, res proc.Result, err error) error {
	reason := failureLines(string(res.Stderr))
	if len(reason) == 0 {
		return fmt.Errorf("cannot read the remote %s: %w", remote, err)
	}
	return fmt.Errorf("cannot read the remote %s%s", remote, withColon(reason))
}

// Push sends one local branch to the branch of the same name on remote and
// sets it as the upstream. The refspec is spelled out in full, so neither
// `push.default` nor a configured `remote.<name>.push` can widen it, and it
// carries no `+`, so it can never force. Tags do not follow.
//
// Push does not decide whether the branch may be pushed; the caller does.
// urls are the remote's push URLs: when one holds credentials, or the list is
// empty or nil, the error carries nothing that git wrote.
func (r Repo) Push(ctx context.Context, remote, branch string, urls []string) error {
	if remote == "" || strings.HasPrefix(remote, "-") {
		return fmt.Errorf("git push: invalid remote %q", remote)
	}
	// A "*" would turn the refspec into a pattern over many branches, and
	// ":" or "+" would change its meaning, so only a plain name gets through.
	if !plainBranchRE.MatchString(branch) || strings.Contains(branch, "..") ||
		strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.Contains(branch, "//") {
		return fmt.Errorf("git push: %q is not a plain branch name", branch)
	}
	ref := "refs/heads/" + branch
	args := []string{"push", "--no-follow-tags", "--set-upstream", "--", remote, ref + ":" + ref}
	// Decided from the addresses alone, before git runs.
	withhold := len(urls) == 0 || slices.ContainsFunc(urls, holdsCredentials)
	res, err := r.runWith(ctx, untraced(pushTimeout), args...)
	if err == nil {
		return nil
	}
	return pushError(res, err, withhold)
}

// traceVars are git's variables that name a trace target.
var traceVars = []string{
	"GIT_TRACE", "GIT_TRACE_CURL", "GIT_TRACE_FSMONITOR", "GIT_TRACE_PACK_ACCESS", "GIT_TRACE_PACKET",
	"GIT_TRACE_PACKFILE", "GIT_TRACE_PERFORMANCE", "GIT_TRACE_REFS", "GIT_TRACE_SETUP", "GIT_TRACE_SHALLOW",
	"GIT_TRACE_WORKING_TREE_ENCODING", "GIT_TRACE2", "GIT_TRACE2_EVENT", "GIT_TRACE2_PERF",
}

// untraced turns all of git's tracing off, to a file included: rig prints no
// trace, and a user who wants one runs git push.
func untraced(timeout time.Duration) proc.Options {
	o := proc.Options{Env: slices.Clone(env), Timeout: timeout}
	for _, name := range traceVars {
		// "0" also overrides a trace2.*Target of the user's or system's config.
		o.Env = append(o.Env, name+"=0")
	}
	// Set to anything, even "0", GIT_CURL_VERBOSE traces: it must not be passed on.
	return without(o, "GIT_CURL_VERBOSE")
}

// without keeps the variable, its name in any case, out of what o inherits.
func without(o proc.Options, variable string) proc.Options {
	if _, ok := os.LookupEnv(variable); ok {
		for _, kv := range os.Environ() {
			if name, _, _ := strings.Cut(kv, "="); !strings.EqualFold(name, variable) {
				o.EnvAllow = append(o.EnvAllow, name)
			}
		}
	}
	return o
}

// withheld is printed in place of git's text when an address holds credentials.
const withheld = "git's message is not shown, because an address of origin may hold a user name, " +
	`password or token; run "git push" to see it`

var (
	helperRE  = regexp.MustCompile(`^[A-Za-z0-9+.-]+::`)
	encodedRE = regexp.MustCompile(`(?i)%(40|3a|2f|3f|23|25)`)
	plainRE   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	scpRE     = regexp.MustCompile(`^[^@/:#%]+@[^@/:]+:[^@]*$`)
)

// holdsCredentials reads an address by the task file's table, first row that
// fits. It fails closed: only what the table calls clean is clean.
func holdsCredentials(address string) bool {
	scheme, rest, isURL := strings.Cut(address, "://")
	switch {
	case helperRE.MatchString(address),
		strings.Contains(address, "?"), encodedRE.MatchString(address),
		isURL && (strings.Contains(address, "#") || !plainRE.MatchString(scheme)):
		return true
	case !strings.Contains(address, "@"):
		return false
	case isURL:
		user := rest[:strings.LastIndex(rest, "@")]
		ssh := slices.Contains([]string{"ssh", "git+ssh", "ssh+git"}, strings.ToLower(scheme))
		return user == "" || strings.ContainsAny(user, "@:/%") || user != "git" && !ssh
	}
	return !scpRE.MatchString(address)
}

// pushError words a failed push from what git wrote.
func pushError(res proc.Result, err error, withhold bool) error {
	lines := []string{withheld}
	if !withhold {
		// Some versions of git leave a pre-push hook's stdout on stdout.
		stdout := whole(res.Stdout, res.StdoutTruncated)
		stderr := whole(res.Stderr, res.StderrTruncated)
		lines = failureLines(string(stdout) + "\n" + string(stderr))
		if res.StdoutTruncated || res.StderrTruncated {
			lines = append(lines, "(git's output was too long; the rest is not shown)")
		}
	}
	var ee *proc.ExitError
	switch {
	case errors.As(err, &ee):
		return fmt.Errorf("%w%s", ErrRejected, withColon(lines))
	case len(lines) == 0:
		return fmt.Errorf("git push: %w", err)
	case len(lines) == 1:
		return fmt.Errorf("git push: %s: %w", lines[0], err)
	}
	return fmt.Errorf("git push: %w:%s", err, listed(lines))
}

// whole drops the unfinished last line of a cut stream: it may hold half a secret.
func whole(stream []byte, cut bool) []byte {
	if !cut {
		return stream
	}
	return stream[:bytes.LastIndexAny(stream, "\r\n")+1]
}

func withColon(lines []string) string {
	switch len(lines) {
	case 0:
		return ""
	case 1:
		return ": " + lines[0]
	}
	return ":" + listed(lines)
}

// listed is each of several lines on its own line.
func listed(lines []string) string {
	return "\n  " + strings.Join(lines, "\n  ")
}

const (
	maxLines   = 20
	maxLineLen = 500 // characters
)

// failureLines picks the lines of git's output that give a reason, redacted.
// Unknown lines stay.
func failureLines(out string) []string {
	// Redact before splitting and cutting, so no half of a secret is left.
	raw := strings.Split(strings.ReplaceAll(redact(out), "\r", "\n"), "\n")
	var all []string
	for _, l := range raw {
		// A server's empty line arrives as a bare "remote:".
		if l = strings.TrimRight(l, " \t"); l != "" && l != "remote:" {
			all = append(all, l)
		}
	}
	var lines, summary []string
	for i := 0; i < len(all); i++ {
		l, next := all[i], ""
		if i+1 < len(all) {
			next = all[i+1]
		}
		switch {
		case strings.HasPrefix(l, "hint:"):
		case l == "Please make sure you have the correct access rights" && next == "and the repository exists.":
			i++
		case strings.HasPrefix(l, "To ") && strings.HasPrefix(next, " ! ["):
		case strings.HasPrefix(l, "error: failed to push some refs to "):
			summary = append(summary, l)
		case strings.HasPrefix(l, " ! ["):
			lines = append(lines, l[1:]) // git pads its ref status by one
		default:
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		lines = summary
	}
	dropped := max(0, len(lines)-maxLines)
	lines = lines[dropped:]
	for i, l := range lines {
		if r := []rune(l); len(r) > maxLineLen {
			lines[i] = string(r[:maxLineLen])
		}
	}
	if dropped > 0 {
		lines = append([]string{fmt.Sprintf("(%d earlier lines not shown)", dropped)}, lines...)
	}
	return lines
}

var (
	schemeRE = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://`)
	authRE   = regexp.MustCompile(`(?i)authorization:[ \t]*([^\r\n]*[^ \t\r\n])`)
)

// hidden is a stretch of text to be replaced by with.
type hidden struct {
	from, to int
	with     string
}

// redact removes from text, in every URL, all up to the last "@" and all after
// the first "?", and Authorization header values. All are found in the text as
// given and replaced in one pass.
func redact(text string) string {
	var spans []hidden
	// Every scheme://, so that a URL inside another one is covered too.
	for _, m := range schemeRE.FindAllStringIndex(text, -1) {
		start, word := m[1], text[m[1]:]
		if i := strings.IndexAny(word, " \t\n\f\r"); i >= 0 {
			word = word[:i]
		}
		if at := strings.LastIndex(word, "@"); at >= 0 {
			spans = append(spans, hidden{start, start + at + 1, ""})
		}
		if q := strings.Index(word, "?"); q >= 0 {
			// The quote or colon that closes the URL in a message is not the query.
			end := len(strings.TrimRight(word, `'":,.)`))
			spans = append(spans, hidden{start + q + 1, start + end, "<redacted>"})
		}
	}
	for _, m := range authRE.FindAllStringSubmatchIndex(text, -1) {
		spans = append(spans, hidden{m[2], m[3], "<redacted>"})
	}
	return replace(text, spans)
}

// replace applies the spans at once. Overlapping ones become one: it reads as
// the outer span when one holds the rest, else as <redacted>.
func replace(text string, spans []hidden) string {
	slices.SortFunc(spans, func(a, b hidden) int { return cmp.Or(a.from-b.from, b.to-a.to) })
	var b strings.Builder
	done := 0
	for i := 0; i < len(spans); {
		s := spans[i]
		for i++; i < len(spans) && spans[i].from < s.to; i++ {
			if spans[i].to > s.to {
				s.to, s.with = spans[i].to, "<redacted>"
			}
		}
		b.WriteString(text[done:s.from])
		b.WriteString(s.with)
		done = s.to
	}
	b.WriteString(text[done:])
	return b.String()
}

// UnlandedCount is the number of commits reachable from tip but not from ref.
func (r Repo) UnlandedCount(ctx context.Context, tip, ref string) (int, error) {
	out, err := r.out(ctx, "rev-list", "--count", tip, "--not", ref, "--")
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return 0, fmt.Errorf("git rev-list: unexpected output %q", out)
	}
	return n, nil
}
