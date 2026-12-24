package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	authjira "github.com/AindriuB/rig/internal/auth/jira"
	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/forge"
	"github.com/AindriuB/rig/internal/secret"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/tracker"
	exectracker "github.com/AindriuB/rig/internal/tracker/exec"
	"github.com/AindriuB/rig/internal/tracker/github"
	"github.com/AindriuB/rig/internal/tracker/gitlab"
	jiratracker "github.com/AindriuB/rig/internal/tracker/jira"
	"github.com/AindriuB/rig/internal/workflow"
)

// Why a tracker cannot be used. Each is exit 2; `rig tracker status` reports
// the last two instead.
var (
	errNoTracker = errors.New("no tracker is configured: tracker.kind is local or unset")
	errNoLogin   = errors.New("no tracker login")
	errUntrusted = errors.New("tracker configuration is not trusted")
)

// inertKindError is errNoTracker for a repository whose only tracker.kind is
// in the global file or rig.json; it carries the hint that says how to opt in.
type inertKindError struct{ hint string }

func (e *inertKindError) Error() string { return errNoTracker.Error() + "\n" + e.hint }
func (e *inertKindError) Unwrap() error { return errNoTracker }

// trackerLink names the tracker a task's external link points at.
type trackerLink struct {
	Kind, Host, Project string
}

// trackerSpec is what the config says about the tracker, with the login
// resolved: everything needed to build the adapter, and nothing built.
type trackerSpec struct {
	Kind    string
	Trusted bool
	// KindScope is where Kind was set: local or repo.
	KindScope string
	Link      trackerLink
	Dir       string
	Jira      jiratracker.Config
	Exec      []string
	GitHub    github.Options
	GitLab    gitlab.Options
}

// tracker builds the adapter for a spec. It is a field of app so a test can
// put a fake in its place.
type trackerBuilder func(ctx context.Context, spec trackerSpec) (tracker.Tracker, error)

// buildTracker is the production app.tracker.
func (a *app) buildTracker(_ context.Context, spec trackerSpec) (tracker.Tracker, error) {
	switch spec.Kind {
	case config.TrackerJira:
		spec.Jira.HTTPClient = a.httpClient
		return jiratracker.New(spec.Jira)
	case config.TrackerExec:
		return exectracker.New(spec.Exec, exectracker.Options{Dir: spec.Dir})
	case config.TrackerGitHub:
		return github.New(spec.GitHub)
	case config.TrackerGitLab:
		return gitlab.New(spec.GitLab)
	}
	return nil, fmt.Errorf("no adapter for tracker %q in this build", spec.Kind)
}

// selectTracker reads the config for the repository at dir and returns the
// tracker adapter and what describes it. It makes no tracker call.
func (a *app) selectTracker(ctx context.Context, dir string) (tracker.Tracker, trackerSpec, error) {
	spec, err := a.trackerSpec(ctx, dir)
	if err != nil {
		return nil, spec, err
	}
	build := a.tracker
	if build == nil {
		build = a.buildTracker
	}
	tr, err := build(ctx, spec)
	return tr, spec, err
}

// urlHost is the host of a tracker.url value, with or without a scheme.
func urlHost(s string) string {
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// trackerSpec resolves tracker.kind and what the adapter for it needs.
// Returned with an error, the spec still holds what could be read (the kind,
// whether it is trusted).
func (a *app) trackerSpec(ctx context.Context, dir string) (trackerSpec, error) {
	b := *a
	b.cwd = dir
	layers, root, _, err := b.openConfig(ctx)
	if err != nil {
		return trackerSpec{}, err
	}
	if root == "" {
		root = dir
	}
	spec := trackerSpec{Kind: config.TrackerLocal, Dir: root}
	kv, inert := layers.TrackerKind()
	spec.Kind, _ = kv.Value.(string)
	spec.KindScope = kv.Scope
	if spec.Kind == "" || spec.Kind == config.TrackerLocal {
		spec.Kind = config.TrackerLocal
		spec.Trusted = true
		if inert.Kind != "" {
			return spec, &inertKindError{hint: config.TrackerHint(inert)}
		}
		return spec, errNoTracker
	}
	tc, err := layers.Tracker()
	if err != nil {
		return spec, err
	}
	// The trust check: a tracker.url the repository itself supplies is refused.
	uv, err := layers.TrackerURL()
	if err != nil {
		return spec, fmt.Errorf("%w: %w", errUntrusted, err)
	}
	spec.Trusted = true
	site, _ := uv.Value.(string)
	spec.Link = trackerLink{Kind: spec.Kind}

	switch spec.Kind {
	case config.TrackerJira:
		host, err := authjira.Host(site)
		if err != nil {
			return spec, err
		}
		spec.Link.Host = host
		user, token, err := a.jiraLogin(ctx, host, layers.RepoKey(), layers.JiraAPI())
		if err != nil {
			return spec, err
		}
		spec.Jira = jiratracker.Config{
			Site: site, User: user, Token: token, API: layers.JiraAPI(), Project: tc.Project,
		}
		spec.Jira.EpicField = layerStr(layers, config.KeyTrackerJiraEpicField)
		spec.Jira.AcceptanceField = layerStr(layers, config.KeyTrackerJiraAcceptanceField)
	case config.TrackerExec:
		v, err := layers.TrackerCommand()
		if err != nil {
			return spec, err
		}
		argv, _ := v.Value.([]string)
		if len(argv) == 0 || v.Scope == config.ScopeLocal || v.Scope == config.ScopeRigJSON {
			spec.Trusted = false
			return spec, fmt.Errorf("%w: tracker.exec needs tracker.command set in the global config", errUntrusted)
		}
		spec.Exec = argv
	case config.TrackerGitHub, config.TrackerGitLab:
		host, project := "", tc.Project
		if site != "" {
			host = urlHost(site)
		}
		def := "github.com"
		if spec.Kind == config.TrackerGitLab {
			def = "gitlab.com"
		}
		// forge.host stands for this tracker's server only when forge.kind
		// is unset or names the same kind. It may carry a port, which the
		// origin's repo key does not, so the two are compared by host name.
		forgeHost, forgeName := "", ""
		if v, ok := layers.Get(config.KeyForgeHost); ok {
			forgeHost, _ = v.Value.(string)
			forgeHost = strings.ToLower(forgeHost)
		}
		cfgKind := ""
		if v, ok := layers.Get(config.KeyForgeKind); ok {
			cfgKind, _ = v.Value.(string)
		}
		switch {
		case cfgKind != "" && cfgKind != spec.Kind:
			forgeHost = ""
		case cfgKind == "" && forgeHost != "":
			// As rig login does: with no forge.kind, a forge.host that
			// names the other forge is not this tracker's server.
			if k, ok := forge.KindForHost(forgeHost); ok && string(k) != spec.Kind {
				forgeHost = ""
			}
		}
		if forgeHost != "" {
			forgeName = forgeHost
			if h, _, err := net.SplitHostPort(forgeHost); err == nil {
				forgeName = h
			}
		}
		// Without this, an unclear origin would leave github.com by default.
		if host == "" && layers.RemoteUnclear() {
			return spec, errors.New("origin's address is unclear and may hold a password or token: set tracker.url to the tracker's address")
		}
		if key := layers.RepoKey(); key != "" {
			h, path, _ := strings.Cut(key, "/")
			// Only the forge's own host is taken from the remote. Any other
			// host (an SSH alias such as github-work, or a self-hosted
			// server nobody configured) is refused rather than guessed:
			// a guess could read and link an issue on the wrong server.
			if lh := strings.ToLower(h); host == "" {
				switch {
				case lh == def:
					host = lh
				case forgeName != "" && lh == forgeName:
					host = forgeHost
				default:
					return spec, fmt.Errorf("origin host %q is not %s or the configured forge.host: set tracker.url to the tracker's address", h, def)
				}
			}
			if project == "" {
				project = path
			}
		}
		if project == "" {
			return spec, errors.New("no repository for the tracker: set tracker.project or add an origin remote")
		}
		if host == "" {
			host = def
			if forgeHost != "" {
				host = forgeHost
			}
		}
		spec.Link.Host, spec.Link.Project = host, project
		if host == def {
			host = ""
		}
		if spec.Kind == config.TrackerGitHub {
			spec.GitHub = github.Options{Repo: project, Host: host, Dir: root}
		} else {
			spec.GitLab = gitlab.Options{Project: project, Host: host, Dir: root}
		}
	default:
		return spec, fmt.Errorf("no adapter for tracker %q", spec.Kind)
	}
	return spec, nil
}

func layerStr(l *config.Layers, key string) string {
	v, _ := l.Get(key)
	s, _ := v.Value.(string)
	return s
}

// jiraLogin finds the Jira login: RIG_JIRA_TOKEN if set, else the first
// secret under the repository's account, then the global one. A secret with
// no user is a personal access token, and gives the user "". An environment
// token with no stored secret is a personal access token only on API v2.
func (a *app) jiraLogin(ctx context.Context, host, repoKey, api string) (user, token string, err error) {
	var found *secret.Secret
	var lookupErr error
search:
	for _, account := range authjira.Accounts(host, repoKey) {
		for _, kind := range storeKinds() {
			st, err := a.secrets(kind)
			if err == nil {
				var sec secret.Secret
				if sec, err = st.Get(ctx, account); err == nil {
					found = &sec
					break search
				}
			}
			if !errors.Is(err, secret.ErrNotFound) {
				lookupErr = fmt.Errorf("%s store: %w", kind, err)
			}
		}
	}
	if found != nil {
		user, token = found.User, found.Token
	}
	if env := a.getenv(jiraTokenEnv); env != "" {
		if found == nil && api != "v2" {
			return "", "", fmt.Errorf("%w: %s is set but no user is stored; run rig login jira", errNoLogin, jiraTokenEnv)
		}
		token = env
	}
	if token == "" {
		msg := "no Jira login: run rig login jira"
		if lookupErr != nil {
			msg += " (" + lookupErr.Error() + ")"
		}
		return "", "", fmt.Errorf("%w: %s", errNoLogin, msg)
	}
	return user, token, nil
}

// trackerCmd implements `rig tracker`: pull, refresh, report, show and status. Exit
// codes: 0 done; 1 refused (a state outside the intake states); 2 usage, no
// tracker, a failed read, or any item that failed.
func (a *app) trackerCmd(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return a.groupHelp("tracker", "")
	}
	rest := args[1:]
	switch args[0] {
	case "pull":
		return a.trackerPull(ctx, rest)
	case "push":
		return a.trackerPush(ctx, rest)
	case "refresh":
		return a.trackerRefresh(ctx, rest)
	case "report":
		return a.trackerReport(ctx, rest)
	case "show":
		return a.trackerShow(ctx, rest)
	case "status":
		return a.trackerStatus(ctx, rest)
	}
	return a.groupHelp("tracker", args[0])
}

// takeChildren removes --children and --children=<depth> from args and
// returns the depth: 0 when absent, 1 when bare.
func takeChildren(args []string) (rest []string, depth int, err error) {
	for _, arg := range args {
		name, val, hasVal := strings.Cut(arg, "=")
		if name != "--children" {
			rest = append(rest, arg)
			continue
		}
		depth = 1
		if hasVal {
			n, perr := strconv.Atoi(val)
			if perr != nil || n < 1 {
				return nil, 0, fmt.Errorf("--children wants a depth of 1 or more, not %q", val)
			}
			depth = n
		}
	}
	return rest, depth, nil
}

// pullItem is one entry of `rig tracker pull --json`.
type pullItem struct {
	Task     workflow.TaskView `json:"task"`
	Key      string            `json:"key"`
	Existing bool              `json:"existing"`
	Parent   string            `json:"parent"`
	Warnings []string          `json:"warnings"`
}

// pullOut is `rig tracker pull --json`.
type pullOut struct {
	Items   []pullItem `json:"items"`
	Skipped int        `json:"skipped"`
}

func (a *app) trackerPull(ctx context.Context, args []string) int {
	const cmd = "tracker pull"
	const use = "usage: rig tracker pull <key> | --query <q> | --label <l> [--children[=<depth>]] [--limit <n>] [--state <s>] [--actor <name>] [--json] [--repo <dir>]"
	args, depth, err := takeChildren(args)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	query, label, limit, state, repo := fs.str("--query"), fs.str("--label"), fs.str("--limit"), fs.str("--state"), fs.str("--repo")
	asJSON := fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) > 1 {
		return a.fail(cmd, "%s", use)
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	sources := len(pos)
	for _, s := range []string{*query, *label} {
		if s != "" {
			sources++
		}
	}
	if sources != 1 {
		return a.fail(cmd, "give exactly one of <key>, --query and --label\n%s", use)
	}
	lim := 50
	if *limit != "" {
		if lim, err = strconv.Atoi(*limit); err != nil || lim < 1 {
			return a.fail(cmd, "--limit must be a number of 1 or more")
		}
	}
	w, err := a.openWorkPlain(ctx, *repo, true)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	// Before the tracker is read.
	startState, err := intakeState(w.wf, *state)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	tr, spec, err := a.selectTracker(ctx, w.dir)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}

	failed, skipped := false, 0
	fail := func(format string, args ...any) {
		_, _ = fmt.Fprintf(a.stderr, "rig %s: %s\n", cmd, fmt.Sprintf(format, args...))
		failed = true
		skipped++
	}
	type entry struct {
		key   string
		depth int
	}
	var queue []entry
	switch {
	case len(pos) == 1:
		queue = append(queue, entry{pos[0], 0})
	default:
		q := tracker.Query{Text: *query, Limit: lim}
		if *label != "" {
			q.Labels = []string{*label}
		}
		refs, err := tr.Search(ctx, q)
		switch {
		case errors.Is(err, tracker.ErrUnsupported):
			_, _ = fmt.Fprintf(a.stderr, "rig %s: warning: this tracker cannot search\n", cmd)
		case err != nil:
			return a.fail(cmd, "search: %v", err)
		}
		if len(refs) > lim {
			refs = refs[:lim]
		}
		for _, r := range refs {
			if err := checkIssueKey("search result", r.Key); err != nil {
				fail("%v", err)
				continue
			}
			queue = append(queue, entry{r.Key, 0})
		}
	}

	out := pullOut{Items: []pullItem{}}
	seen := map[string]bool{}
	for len(queue) > 0 {
		e := queue[0]
		queue = queue[1:]
		if seen[strings.ToLower(e.key)] {
			continue
		}
		seen[strings.ToLower(e.key)] = true
		item, err := intake(ctx, a, w.st, tr, w.wf, e.key, intakeOpts{State: startState, Link: spec.Link})
		if err != nil {
			fail("%s: %v", e.key, err)
			continue
		}
		v, err := w.view(ctx, item.Task)
		if err != nil {
			fail("%s: %v", e.key, err)
			continue
		}
		pi := pullItem{Task: v, Key: item.Key, Existing: item.Existing, Parent: item.Parent, Warnings: item.Warnings}
		if pi.Warnings == nil {
			pi.Warnings = []string{}
		}
		if e.depth < depth {
			refs, err := tr.Children(ctx, e.key)
			switch {
			case errors.Is(err, tracker.ErrUnsupported):
				pi.Warnings = append(pi.Warnings, "this tracker cannot list children")
			case err != nil:
				fail("%s: children: %v", e.key, err)
			default:
				for _, r := range refs {
					if err := checkIssueKey("child", r.Key); err != nil {
						fail("%s: %v", e.key, err)
						continue
					}
					queue = append(queue, entry{r.Key, e.depth + 1})
				}
			}
		}
		out.Items = append(out.Items, pi)
	}
	out.Skipped = skipped
	if *asJSON {
		if code := a.printJSON(out); code != 0 {
			return code
		}
	} else {
		for _, it := range out.Items {
			mark := ""
			if it.Existing {
				mark = "  (existing)"
			}
			_, _ = fmt.Fprintf(a.stdout, "%s  %s  %s  %s%s\n", mdLine(it.Key), it.Task.Short, it.Task.State, mdLine(it.Task.Title), mark)
			for _, w := range it.Warnings {
				_, _ = fmt.Fprintf(a.stdout, "  warning: %s\n", w)
			}
		}
		if skipped > 0 {
			_, _ = fmt.Fprintf(a.stdout, "skipped %d\n", skipped)
		}
	}
	if failed {
		return 2
	}
	return 0
}

// replacedField is a local value a refresh overwrote.
type replacedField struct {
	Field string `json:"field"`
	Lost  any    `json:"lost"`
}

// refreshTask is one entry of `rig tracker refresh --json`.
type refreshTask struct {
	Task     string          `json:"task"`
	Key      string          `json:"key"`
	Status   string          `json:"status"`
	Changed  []string        `json:"changed"`
	Replaced []replacedField `json:"replaced"`
	Error    string          `json:"error,omitempty"`
	Warnings []string        `json:"warnings,omitempty"`
}

// refreshOut is `rig tracker refresh --json`.
type refreshOut struct {
	Tasks []refreshTask `json:"tasks"`
}

// refreshPlan is what a refresh would write for a task as it is now.
type refreshPlan struct {
	changed  []string
	replaced []replacedField
	events   []store.Event
}

// planRefresh compares the issue's owned values with the task's. The tracker
// wins: a changed value is written, and one the task had edited since the
// last snapshot is also reported as replaced. The snapshot is written when
// any field changed or the snapshot no longer matches the issue.
func (a *app) planRefresh(t store.Task, issue tracker.Issue, values map[string]any) (refreshPlan, error) {
	ext := t.External
	var p refreshPlan
	changes := map[string]any{}
	for _, name := range sortedNames(values) {
		cur, v := currentValue(t, name), values[name]
		if sameValue(cur, v) {
			continue
		}
		changes[name] = v
		p.changed = append(p.changed, name)
		if snap, ok := ext.Snapshot[name]; ok && !sameValue(cur, snap) {
			p.replaced = append(p.replaced, replacedField{Field: name, Lost: cur})
		}
	}
	snapSame := ext.Rev == issue.Rev && len(ext.Snapshot) == len(values)
	for name, v := range values {
		if snap, ok := ext.Snapshot[name]; !ok || !sameValue(snap, v) {
			snapSame = false
		}
	}
	if len(changes) == 0 && snapSame {
		return p, nil
	}
	evs, err := fieldEvents(changes)
	if err != nil {
		return p, err
	}
	sync, err := store.NewEvent(store.KindTrackerSync, store.TrackerSyncData{At: a.now().UTC(), Rev: issue.Rev, Values: values, Parent: trackerParent(ext, issue)})
	if err != nil {
		return p, err
	}
	evs = append(evs, sync)
	p.events = evs
	return p, nil
}

// trackerParent is the `parent` of a snapshot of is, read for the link x: nil
// when is names none, as also from a tracker that cannot report parents.
func trackerParent(x *store.External, is tracker.Issue) *store.TrackerParent {
	p := &store.TrackerParent{Kind: x.Kind, Host: x.Host, Project: x.Project, Child: x.Key}
	switch {
	case is.Parent != nil:
		if checkIssueKey("parent", is.Parent.Key) != nil {
			return nil
		}
		p.Issue = is.Parent.Key
	case is.Foreign != "":
		p.Foreign = is.Foreign
	default:
		return nil
	}
	return p
}

// parentRecorded reports whether the link already names key as a parent the
// tracker showed.
func parentRecorded(x *store.External, key string) bool {
	return x.SawParent(key) || strings.EqualFold(x.ParentKey, key)
}

// parentSync is a tracker-sync that records the parent key. It repeats the
// whole snapshot, as older rigs replace theirs with it.
func (a *app) parentSync(x *store.External, key string) (store.Event, error) {
	return store.NewEvent(store.KindTrackerSync, store.TrackerSyncData{
		At: a.now().UTC(), Rev: x.Rev, Values: x.Snapshot,
		Parent: &store.TrackerParent{Kind: x.Kind, Host: x.Host, Project: x.Project, Child: x.Key, Issue: key},
	})
}

// attachPending reports whether push has yet to attach the issue of x to the
// parent parentKey.
func attachPending(x *store.External, log []store.Event, l trackerLink, parentKey string) bool {
	if strings.EqualFold(x.ParentKey, parentKey) {
		return false
	}
	_, ok := pendingAttach(log, l, x.Key)
	return ok
}

// parentSeen reports whether the tracker showed t's issue under the issue pt is
// linked to now, under t's current link. log is t's log.
func parentSeen(ctx context.Context, w *work, t, pt store.Task, log []store.Event) (bool, error) {
	x, px := t.External, pt.External
	if x.Kind != px.Kind || !strings.EqualFold(x.Host, px.Host) || !strings.EqualFold(x.Project, px.Project) {
		return false, nil
	}
	if parentRecorded(x, px.Key) {
		return true, nil
	}
	// An older rig's intake recorded only the parent task, so it counts until
	// either task has a link event.
	linked := func(e store.Event) bool { return e.Kind == store.KindExternal && e.V == store.Version }
	var created store.CreatedData
	older := len(log) > 0 && log[0].Kind == store.KindCreated && json.Unmarshal(log[0].Data, &created) == nil &&
		created.External != nil && created.Parent == pt.ID && (created.Snapshot == nil || created.Snapshot.Parent == nil)
	if !older || slices.ContainsFunc(log, linked) {
		return false, nil
	}
	plog, err := w.st.Events(ctx, pt.ID)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(plog, func(e store.Event) bool { return linked(e) && e.Time.After(log[0].Time) }), nil
}

// parentFor is the id of the task that the issue parentKey is linked to
// among tasks, as t's parent, or "" with a warning when that parent would
// make a cycle. It reads nothing but its arguments.
func parentFor(t store.Task, parentKey string, tasks []store.Task) (string, string) {
	ext := t.External
	pt, ok := store.Linked(&store.External{Kind: ext.Kind, Host: ext.Host, Project: ext.Project, Key: parentKey}, tasks)
	if !ok {
		return "", ""
	}
	if err := store.CheckParent(t.ID, pt.ID, tasks); err != nil {
		return "", fmt.Sprintf("parent %s of %s is not linked: %v", parentKey, ext.Key, err)
	}
	return pt.ID, ""
}

// parentCleared reports whether the latest parent event since the latest link
// event is an empty one: the user cleared the parent, and it stays cleared.
func parentCleared(log []store.Event) bool {
	for i := len(log) - 1; i >= 0; i-- {
		switch log[i].Kind {
		case store.KindExternal:
			return false
		case store.KindParent:
			var d store.ParentData
			return json.Unmarshal(log[i].Data, &d) == nil && d.Task == ""
		}
	}
	return false
}

// resolveParent links t to the task for the issue parentKey, once that parent
// is in the store, and records the parent if the link does not name it yet. A parent that would make a cycle is a warning, and no
// parent is set. A parent the user cleared is left alone. With dry it writes nothing. It adds "parent" to res.Changed
// when the parent is, or would be, set.
func (a *app) resolveParent(ctx context.Context, w *work, t store.Task, parentKey string, dry bool, res *refreshTask) error {
	ext := t.External
	log, err := w.st.Events(ctx, t.ID)
	if err != nil || parentCleared(log) {
		return err
	}
	find := func(tasks []store.Task) (string, string) { return parentFor(t, parentKey, tasks) }
	tasks, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	parent, warn := find(tasks)
	if warn != "" {
		res.Warnings = append(res.Warnings, warn)
	}
	if parent == "" {
		return nil
	}
	if !dry {
		var applied bool
		_, _, err = w.st.UpdateLog(ctx, t.ID, func(cur store.Task, _ []store.Finding, log []store.Event) ([]store.Event, error) {
			if cur.Parent != "" || parentCleared(log) || cur.External == nil || cur.External.Kind != ext.Kind || !strings.EqualFold(cur.External.Key, ext.Key) {
				return nil, nil
			}
			all, err := w.st.Tasks(ctx, store.TaskFilter{})
			if err != nil {
				return nil, err
			}
			id, _ := find(all)
			if id == "" {
				return nil, nil
			}
			ev, err := store.NewEvent(store.KindParent, store.ParentData{Task: id})
			if err != nil {
				return nil, err
			}
			evs := []store.Event{ev}
			if !parentRecorded(cur.External, parentKey) {
				sync, err := a.parentSync(cur.External, parentKey)
				if err != nil {
					return nil, err
				}
				evs = append(evs, sync)
			}
			applied = true
			return evs, nil
		})
		if err != nil {
			return err
		}
		if !applied {
			return nil
		}
	}
	res.Changed = append(res.Changed, "parent")
	return nil
}

// refreshParent sets the issue's current parent on a task with none, and
// otherwise reports a parent that no longer matches the issue's.
func (a *app) refreshParent(ctx context.Context, w *work, tr tracker.Tracker, spec trackerSpec, t store.Task, issue tracker.Issue, dry bool, res *refreshTask) error {
	if p := issue.Parent; p != nil {
		if err := checkIssueKey("parent", p.Key); err != nil {
			res.Warnings = append(res.Warnings, err.Error())
			return nil
		}
	}
	// The task is judged as it is now that the issue has been read.
	cur, err := w.st.Task(ctx, t.ID)
	if err != nil {
		return err
	}
	if _, same := store.Linked(t.External, []store.Task{cur}); !same {
		return nil
	}
	if cur.Parent != "" {
		return a.parentDrift(ctx, w, tr, spec, cur, issue, dry, res)
	}
	if issue.Parent == nil {
		return nil
	}
	return a.resolveParent(ctx, w, cur, issue.Parent.Key, dry, res)
}

// parentDrift compares the issue's parent with t's parent task, when that is
// linked to the same tracker. It warns of a difference, and records a parent
// seen for the first time. The parent is never moved.
func (a *app) parentDrift(ctx context.Context, w *work, tr tracker.Tracker, spec trackerSpec, t store.Task, issue tracker.Issue, dry bool, res *refreshTask) error {
	tasks, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	i := slices.IndexFunc(tasks, func(x store.Task) bool { return x.ID == t.Parent })
	if i < 0 || tasks[i].External == nil || linkMismatch(tasks[i].External, spec) != "" {
		return nil
	}
	pt := tasks[i]
	key := pt.External.Key
	if issue.Parent != nil && strings.EqualFold(issue.Parent.Key, key) {
		if dry || parentRecorded(t.External, issue.Parent.Key) {
			return nil
		}
		return a.recordParent(ctx, w, spec, t, issue.Parent.Key)
	}
	log, err := w.st.Events(ctx, t.ID)
	if err != nil {
		return err
	}
	seen, err := parentSeen(ctx, w, t, pt, log)
	if err != nil {
		return err
	}
	warn := func(format string, args ...any) {
		res.Warnings = append(res.Warnings, fmt.Sprintf(format, args...))
	}
	notChecked := func(err error) {
		warn("the parent of %s was not checked against %s (task %s): %v", t.External.Key, key, pt.Short, err)
	}
	is := "is"
	if seen {
		is = "is now"
	}
	moved := func(under, to string) {
		warn("%s %s under %s, but the task's parent is %s (task %s); to move it run rig task parent %s %s",
			t.External.Key, is, under, key, pt.Short, t.Short, to)
	}
	switch {
	case issue.Parent != nil:
		under := issue.Parent.Key
		link := *t.External
		link.Key = under
		if nt, ok := store.Linked(&link, tasks); ok {
			if err := store.CheckParent(t.ID, nt.ID, tasks); err != nil {
				warn("%s %s under %s, but the task's parent is %s (task %s); task %s cannot be the parent: %v",
					t.External.Key, is, under, key, pt.Short, nt.Short, err)
				return nil
			}
			moved(under, nt.Short)
			return nil
		}
		// A Jira issue that moved has a new key: it may be the same parent.
		if t.External.Kind == config.TrackerJira {
			_, err := tr.Issue(ctx, key)
			var renamed *jiratracker.MovedError
			switch {
			case errors.As(err, &renamed):
				if strings.EqualFold(renamed.Got, under) {
					warn("%s is under %s, the new key of the parent %s (task %s); run rig task link %s %s",
						t.External.Key, under, key, pt.Short, pt.Short, under)
					return nil
				}
			case err != nil:
				notChecked(fmt.Errorf("%w; the tracker shows %s under %s", err, t.External.Key, under))
				return nil
			}
		}
		moved(under, "<the task for "+under+">")
	case issue.Foreign != "":
		moved(mdLine(issue.Foreign), "none")
	default:
		pending := attachPending(t.External, log, spec.Link, key)
		if !pending && !seen {
			return nil
		}
		caps, err := tr.Capabilities(ctx)
		switch {
		case err != nil:
			notChecked(err)
		case !caps.Parent:
			// A tracker that cannot report parents says nothing by giving none.
		case pending:
			warn("%s is not attached to its parent %s (task %s) yet; run rig tracker push %s",
				t.External.Key, key, pt.Short, t.Short)
		default:
			moved("no parent", "none")
		}
	}
	return nil
}

// recordParent records that the tracker showed t's issue under key, its parent
// task's issue, unless an attach is pending or t changed meanwhile.
func (a *app) recordParent(ctx context.Context, w *work, spec trackerSpec, t store.Task, key string) error {
	_, _, err := w.st.UpdateLog(ctx, t.ID, func(cur store.Task, _ []store.Finding, log []store.Event) ([]store.Event, error) {
		if _, same := store.Linked(t.External, []store.Task{cur}); !same || cur.Parent != t.Parent ||
			parentRecorded(cur.External, key) || attachPending(cur.External, log, spec.Link, key) {
			return nil, nil
		}
		sync, err := a.parentSync(cur.External, key)
		return []store.Event{sync}, err
	})
	return err
}

// linkMismatch says how a task's link differs from the configured tracker, or
// "" when it is the same one. The kind and host always count; for GitHub and
// GitLab so does the project.
func linkMismatch(ext *store.External, spec trackerSpec) string {
	l := spec.Link
	same := ext.Kind == l.Kind && strings.EqualFold(ext.Host, l.Host)
	if same && (l.Kind == config.TrackerGitHub || l.Kind == config.TrackerGitLab) {
		same = strings.EqualFold(ext.Project, l.Project)
	}
	if same {
		return ""
	}
	return fmt.Sprintf("linked to %s, but the tracker is %s", linkName(ext.Kind, ext.Host, ext.Project), linkName(l.Kind, l.Host, l.Project))
}

func linkName(kind, host, project string) string {
	return strings.Join(slices.DeleteFunc([]string{kind, host, project}, func(s string) bool { return s == "" }), " ")
}

// refreshOne re-reads the issue t is linked to and brings its owned fields up
// to date. With dry it writes nothing.
func (a *app) refreshOne(ctx context.Context, w *work, tr tracker.Tracker, spec trackerSpec, t store.Task, dry bool) refreshTask {
	ext := t.External
	res := refreshTask{Task: t.Short, Key: ext.Key, Status: "error", Changed: []string{}, Replaced: []replacedField{}}
	if msg := linkMismatch(ext, spec); msg != "" {
		res.Error = msg
		return res
	}
	issue, err := tr.Issue(ctx, ext.Key)
	if errors.Is(err, tracker.ErrNotFound) {
		res.Status = "gone"
		return res
	}
	if err != nil {
		res.Error = err.Error()
		var moved *jiratracker.MovedError
		if errors.As(err, &moved) {
			res.Error += fmt.Sprintf("; re-link with rig task link %s %s", t.Short, moved.Got)
		}
		return res
	}
	if err := checkIssueKey("issue", issue.Key); err != nil {
		res.Error = err.Error()
		return res
	}
	if !strings.EqualFold(issue.Key, ext.Key) {
		res.Error = fmt.Sprintf("the tracker answered %s for %s; re-link with rig task link %s %s", issue.Key, ext.Key, t.Short, issue.Key)
		return res
	}
	values := ownedValues(w.wf, issue, ext.Owned)
	plan, err := a.planRefresh(t, issue, values)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if !dry && len(plan.events) > 0 {
		_, err = w.st.Update(ctx, t.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
			if cur.External == nil || !strings.EqualFold(cur.External.Key, ext.Key) || cur.External.Kind != ext.Kind {
				return nil, errors.New("the task's link changed during the refresh")
			}
			var err error
			if plan, err = a.planRefresh(cur, issue, values); err != nil {
				return nil, err
			}
			return plan.events, nil
		})
		if err != nil {
			res.Error = err.Error()
			return res
		}
	}
	if err := a.refreshParent(ctx, w, tr, spec, t, issue, dry, &res); err != nil {
		res.Error = err.Error()
		return res
	}
	res.Status = "unchanged"
	if len(plan.changed) > 0 || len(res.Changed) > 0 {
		res.Status = "updated"
		res.Changed = append(plan.changed, res.Changed...)
	}
	if plan.replaced != nil {
		res.Replaced = plan.replaced
	}
	return res
}

func (a *app) trackerRefresh(ctx context.Context, args []string) int {
	const cmd = "tracker refresh"
	const use = "usage: rig tracker refresh [<task> | --all] [--dry-run] [--actor <name>] [--json] [--repo <dir>]"
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	repo := fs.str("--repo")
	all, dry, asJSON := fs.boolean("--all"), fs.boolean("--dry-run"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) > 1 || (len(pos) == 1) == *all {
		return a.fail(cmd, "give exactly one of <task> and --all\n%s", use)
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	w, err := a.openWorkPlain(ctx, *repo, true)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	tr, spec, err := a.selectTracker(ctx, w.dir)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	var tasks []store.Task
	if *all {
		every, err := w.st.Tasks(ctx, store.TaskFilter{})
		if err != nil {
			return a.storeFail(cmd, err)
		}
		for _, t := range every {
			if t.External != nil {
				tasks = append(tasks, t)
			}
		}
	} else {
		t, err := w.st.Task(ctx, pos[0])
		if err != nil {
			return a.storeFail(cmd, err)
		}
		if t.External == nil {
			return a.fail(cmd, "task %s is not linked to an issue", t.Short)
		}
		tasks = append(tasks, t)
	}
	out := refreshOut{Tasks: []refreshTask{}}
	failed := false
	for _, t := range tasks {
		r := a.refreshOne(ctx, w, tr, spec, t, *dry)
		if r.Status == "error" {
			failed = true
			_, _ = fmt.Fprintf(a.stderr, "rig %s: %s: %s\n", cmd, r.Key, r.Error)
		}
		out.Tasks = append(out.Tasks, r)
	}
	if *asJSON {
		if code := a.printJSON(out); code != 0 {
			return code
		}
	} else {
		for _, r := range out.Tasks {
			line := fmt.Sprintf("%s  %s  %s", r.Task, r.Key, r.Status)
			if len(r.Changed) > 0 {
				line += "  " + strings.Join(r.Changed, ",")
			}
			for _, x := range r.Replaced {
				line += "  replaced " + x.Field
			}
			_, _ = fmt.Fprintln(a.stdout, line)
			for _, w := range r.Warnings {
				_, _ = fmt.Fprintf(a.stdout, "  warning: %s\n", w)
			}
		}
	}
	if failed {
		return 2
	}
	return 0
}

func (a *app) trackerShow(ctx context.Context, args []string) int {
	const cmd = "tracker show"
	fs := newFlags()
	repo, asJSON := fs.str("--repo"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail(cmd, "usage: rig tracker show <key> [--json] [--repo <dir>]")
	}
	if err := tracker.ValidateKey(pos[0]); err != nil {
		return a.fail(cmd, "%v", err)
	}
	dir, err := a.repoDir(*repo)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	tr, _, err := a.selectTracker(ctx, dir)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	is, err := tr.Issue(ctx, pos[0])
	if err != nil {
		return a.fail(cmd, "%s: %v", pos[0], err)
	}
	if err := checkIssueKey("issue", is.Key); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if is.Acceptance == nil {
		is.Acceptance = []string{}
	}
	if is.Labels == nil {
		is.Labels = []string{}
	}
	if *asJSON {
		return a.printJSON(is)
	}
	_, _ = fmt.Fprintf(a.stdout, "%s  %s\n", mdLine(is.Key), mdLine(is.Title))
	for _, kv := range [][2]string{
		{"url", is.URL}, {"status", is.Status}, {"type", is.Type}, {"priority", is.Priority},
		{"assignee", is.Assignee}, {"labels", strings.Join(is.Labels, ", ")}, {"rev", is.Rev},
	} {
		if kv[1] != "" {
			_, _ = fmt.Fprintf(a.stdout, "%s: %s\n", kv[0], mdLine(kv[1]))
		}
	}
	if is.Parent != nil {
		_, _ = fmt.Fprintf(a.stdout, "parent: %s\n", mdLine(is.Parent.Key))
	}
	if is.Description != "" {
		_, _ = fmt.Fprintf(a.stdout, "\n%s\n", is.Description)
	}
	for _, c := range is.Acceptance {
		_, _ = fmt.Fprintf(a.stdout, "- %s\n", mdLine(c))
	}
	return 0
}

// trackerLogin is the login part of `rig tracker status --json`.
type trackerLogin struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// trackerStatusOut is `rig tracker status --json`.
type trackerStatusOut struct {
	Kind         string        `json:"kind"`
	KindScope    string        `json:"kindScope"`
	Trusted      bool          `json:"trusted"`
	Capabilities *tracker.Caps `json:"capabilities"`
	Login        trackerLogin  `json:"login"`
	// Project is the configured project's check, for a tracker that can.
	Project *trackerProject `json:"project,omitempty"`
}

// trackerProject is the project part of `rig tracker status --json`: the
// check's result, or Error when the check itself failed.
type trackerProject struct {
	tracker.ProjectInfo
	Error string
}

// MarshalJSON writes exactly {"error": ...} for a failed check and the
// ProjectInfo fields otherwise.
func (p trackerProject) MarshalJSON() ([]byte, error) {
	if p.Error != "" {
		return json.Marshal(struct {
			Error string `json:"error"`
		}{p.Error})
	}
	return json.Marshal(p.ProjectInfo)
}

func (a *app) trackerStatus(ctx context.Context, args []string) int {
	const cmd = "tracker status"
	fs := newFlags()
	repo, asJSON := fs.str("--repo"), fs.boolean("--json")
	if pos, err := fs.parse(args); err != nil || len(pos) > 0 {
		return a.fail(cmd, "usage: rig tracker status [--json] [--repo <dir>]")
	}
	dir, err := a.repoDir(*repo)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	tr, spec, err := a.selectTracker(ctx, dir)
	out := trackerStatusOut{Kind: spec.Kind, KindScope: spec.KindScope, Trusted: spec.Trusted}
	var projectErr error // the project could not be checked: a report, not a failure
	switch {
	case errors.Is(err, errNoLogin), errors.Is(err, errUntrusted):
		out.Login.Error = err.Error()
	case err != nil:
		return a.fail(cmd, "%v", err)
	default:
		caps, cerr := tr.Capabilities(ctx)
		if cerr != nil && !errors.Is(cerr, tracker.ErrAuth) {
			return a.fail(cmd, "%v", cerr)
		}
		if cerr != nil {
			out.Login.Error = cerr.Error()
		} else {
			out.Capabilities, out.Login.OK = &caps, true
			if pc, ok := tr.(tracker.ProjectChecker); ok {
				info, perr := pc.CheckProject(ctx)
				switch {
				case perr == nil:
					out.Project = &trackerProject{ProjectInfo: info}
				case !errors.Is(perr, tracker.ErrUnsupported):
					projectErr = perr
					out.Project = &trackerProject{Error: perr.Error()}
				}
			}
		}
	}
	if *asJSON {
		return a.printJSON(out)
	}
	_, _ = fmt.Fprintf(a.stdout, "kind: %s (%s)\ntrusted: %t\n", out.Kind, out.KindScope, out.Trusted)
	if c := out.Capabilities; c != nil {
		_, _ = fmt.Fprintf(a.stdout, "capabilities: parent=%t children=%t types=%t search=%t comment=%t setStatus=%t\n",
			c.Parent, c.Children, c.Types, c.Search, c.Comment, c.SetStatus)
	}
	if out.Login.OK {
		_, _ = fmt.Fprintln(a.stdout, "login: ok")
	} else {
		_, _ = fmt.Fprintf(a.stdout, "login: failed: %s\n", out.Login.Error)
	}
	switch p := out.Project; {
	case projectErr != nil:
		_, _ = fmt.Fprintf(a.stdout, "project: not checked: %v\n", projectErr)
	case p != nil && !p.Exists:
		_, _ = fmt.Fprintf(a.stdout, "project: %s not found\n", p.Key)
	case p != nil && p.Empty:
		_, _ = fmt.Fprintf(a.stdout, "project: %s ok (no issues yet)\n", p.Key)
	case p != nil:
		_, _ = fmt.Fprintf(a.stdout, "project: %s ok\n", p.Key)
	}
	return 0
}
