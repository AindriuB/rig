package trackersync

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/tracker"
	"github.com/AindriuB/rig/internal/workflow"
)

// sameType reports whether two type names are the same type. Case is ignored:
// GitLab answers in lower case.
func sameType(a, b string) bool { return strings.EqualFold(a, b) }

// typeLevel is the level of the tracker's issue type name, preferring an
// exact match.
func typeLevel(levels map[string]*int, name string) (*int, bool) {
	if l, ok := levels[name]; ok {
		return l, true
	}
	for n, l := range levels {
		if sameType(n, name) {
			return l, true
		}
	}
	return nil, false
}

// ownType is the workflow's spelling of a task's own type, when it is in
// tracker.push.types or tracker.push.levels, ignoring case. Levels count
// because push itself writes them to the task.
func ownType(wf *workflow.Workflow, own string) (string, bool) {
	var types []string
	if wf.Tracker != nil {
		types = wf.Tracker.Push.Types
	}
	names := slices.Concat(types, wf.PushLevels())
	if slices.Contains(names, own) {
		return own, true
	}
	for _, n := range names {
		if sameType(n, own) {
			return n, true
		}
	}
	return "", false
}

// Push is the algorithm behind `rig tracker push`: it selects the tasks,
// types them, and creates their issues, parents first. It writes no output:
// the result carries what to print. A refusal is a Result with Refusals and a
// nil error; an error that came from the store is a *StoreError.
func Push(ctx context.Context, input Input) (Result, error) {
	in := &input
	var res Result
	note := func(format string, args ...any) {
		m := fmt.Sprintf(format, args...)
		res.Messages = append(res.Messages, m)
		if in.OnMessage != nil {
			in.OnMessage(m)
		}
	}
	root, err := in.Store.Task(ctx, in.Task)
	if err != nil {
		return res, &StoreError{err}
	}
	all, err := in.Store.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return res, &StoreError{err}
	}
	byID := map[string]store.Task{}
	for _, t := range all {
		byID[t.ID] = t
	}

	// Step 1: select.
	selected, depths := pushSelect(root, all, in.Tree, in.TreeViews)
	out := Out{DryRun: in.DryRun, Pushed: []Item{}, Skipped: []Item{}, NotPushed: []Item{}}
	var steps []*pushStep
	inRun := map[string]*pushStep{}
	var refusals []string
	refuse := func(t store.Task, format string, args ...any) {
		refusals = append(refusals, fmt.Sprintf("task %s: %s", t.Short, fmt.Sprintf(format, args...)))
	}
	levels := in.Workflow.PushLevels()
	common, err := in.CommonDir(ctx)
	if err != nil {
		return res, err
	}
	repoName := RepoName(common)
	// One level rule for every task: its own type field, then its own linked
	// issue's type, then one below its parent's level (decided by this same
	// rule), else the first level. idx is the position in levels; -1 with a
	// message means the level must come from a type outside levels.
	inSel := map[string]bool{}
	for _, t := range selected {
		inSel[t.ID] = true
	}
	type lvl struct {
		idx int
		bad string
	}
	memo := map[string]lvl{}
	levelIndex := func(name string) int {
		return slices.IndexFunc(levels, func(l string) bool { return sameType(l, name) })
	}
	var levelOf func(t store.Task, seen map[string]bool) lvl
	levelOf = func(t store.Task, seen map[string]bool) lvl {
		if r, ok := memo[t.ID]; ok {
			return r
		}
		var r lvl
		own, _ := t.Fields["type"].(string)
		switch {
		case own != "":
			r = lvl{idx: levelIndex(own)}
		case t.External != nil && t.External.Type != "":
			r = lvl{idx: levelIndex(t.External.Type)}
		default:
			p, ok := byID[t.Parent]
			if !ok || t.Parent == "" || seen[p.ID] || (p.External == nil && !inSel[p.ID]) {
				r = lvl{}
				break
			}
			seen[t.ID] = true
			pl := levelOf(p, seen)
			switch {
			case pl.bad != "":
				r = pl
			case pl.idx < 0:
				pt, _ := p.Fields["type"].(string)
				if pt == "" && p.External != nil {
					pt = p.External.Type
				}
				r = lvl{idx: -1, bad: fmt.Sprintf("parent task %s has type %q, which is not in tracker.push.levels", p.Short, pt)}
			default:
				r = lvl{idx: pl.idx + 1}
			}
		}
		memo[t.ID] = r
		return r
	}
	for i, t := range selected {
		if t.External != nil {
			pk, marker, resume, err := attachIncomplete(ctx, in, t, func(id string) (store.Task, bool) { p, ok := byID[id]; return p, ok })
			if err != nil {
				return res, &StoreError{err}
			}
			if resume {
				steps = append(steps, &pushStep{task: t, depth: depths[i], marker: marker, parentKey: pk, resume: true})
				continue
			}
			out.Skipped = append(out.Skipped, Item{Task: t.Short, Title: t.Title, Key: t.External.Key, Type: t.External.Type, Status: "skipped"})
			continue
		}
		s := &pushStep{task: t, depth: depths[i], marker: Marker(repoName, t)}
		// Steps 2 and 3: the type.
		own, _ := t.Fields["type"].(string)
		switch {
		case own != "":
			if name, ok := ownType(in.Workflow, own); ok {
				s.typ = name
			} else {
				refuse(t, "type %q is not in tracker.push.types", own)
			}
		default:
			lv := levelOf(t, map[string]bool{})
			switch {
			case lv.bad != "":
				refuse(t, "%s", lv.bad)
			case lv.idx < len(levels) && lv.idx >= 0:
				s.typ = levels[lv.idx]
			case len(levels) == 0:
				refuse(t, "the workflow has no tracker.push.levels to choose a type from")
			default:
				refuse(t, "depth %d is beyond tracker.push.levels (%d levels)", lv.idx, len(levels))
			}
		}
		// Step 5: the parent.
		if p, ok := byID[t.Parent]; ok && t.Parent != "" {
			switch {
			case p.External != nil:
				if msg := in.LinkMismatch(p.External, in.Link); msg != "" {
					refuse(t, "parent %s is %s", p.Short, msg)
				}
				s.parentKey, s.parentType = p.External.Key, p.External.Type
			case inRun[p.ID] != nil:
				s.parentTask = p.ID
			default:
				refuse(t, "its parent task %s is not linked to an issue; push it first, or use --tree", p.Short)
			}
		}
		steps = append(steps, s)
		inRun[t.ID] = s
	}
	if len(steps) == 0 {
		res.Out = out
		return res, nil
	}

	// Step 4: check every type against the tracker, before any write.
	caps, err := in.Tracker.Capabilities(ctx)
	if err != nil {
		return res, err
	}
	if !caps.Parent {
		// No parent links here, so nothing to resume.
		kept := steps[:0]
		for _, s := range steps {
			if s.resume {
				x := s.task.External
				out.Skipped = append(out.Skipped, Item{Task: s.task.Short, Title: s.task.Title, Key: x.Key, Type: x.Type, Status: "skipped"})
				continue
			}
			kept = append(kept, s)
		}
		steps = kept
		if len(steps) == 0 {
			res.Out = out
			return res, nil
		}
	}
	creating := 0
	for _, s := range steps {
		if !s.resume {
			creating++
		}
	}
	if creating > 0 && !caps.Create {
		res.Refusals = []string{"this tracker cannot create issues"}
		return res, nil
	}
	var types []tracker.IssueType
	typesKnown := true
	if creating > 0 {
		var err error
		types, err = in.Tracker.IssueTypes(ctx)
		switch {
		case errors.Is(err, tracker.ErrUnsupported):
			typesKnown = false
			note("warning: this tracker lists no issue types; sending no type")
		case err != nil:
			return res, fmt.Errorf("issue types: %w", err)
		}
	}
	level := map[string]*int{}
	for _, it := range types {
		level[it.Name] = it.Level
	}
	for _, s := range steps {
		if s.resume {
			continue
		}
		if !typesKnown {
			s.typ = ""
			continue
		}
		if s.typ == "" {
			continue // already refused
		}
		lv, known := level[s.typ]
		if !known {
			refuse(s.task, "the tracker has no issue type %q", s.typ)
			continue
		}
		parentType := s.parentType
		if p := inRun[s.parentTask]; p != nil {
			parentType = p.typ
		}
		if plv, ok := typeLevel(level, parentType); ok && parentType != "" && lv != nil && plv != nil && *lv >= *plv {
			refuse(s.task, "type %q is not below its parent's type %q", s.typ, parentType)
		}
	}
	if len(refusals) > 0 {
		res.Refusals = refusals
		return res, nil
	}

	withAcceptance := in.WithAcceptance
	payloadOf := func(s *pushStep, parentKey string) tracker.NewIssue {
		ni := tracker.NewIssue{Type: s.typ, Title: s.task.Title, Body: s.task.Body, Labels: []string{s.marker}, ParentKey: parentKey}
		if withAcceptance {
			ni.Acceptance = AcceptanceOf(in.Workflow, s.task)
		}
		return ni
	}
	toPayload := func(ni tracker.NewIssue) *Payload {
		return &Payload{Type: ni.Type, Title: ni.Title, Body: ni.Body, Acceptance: ni.Acceptance, Labels: ni.Labels, ParentKey: ni.ParentKey}
	}

	if in.DryRun {
		for _, s := range steps {
			if s.resume {
				x := s.task.External
				out.Pushed = append(out.Pushed, Item{Task: s.task.Short, Title: s.task.Title, Key: x.Key, Type: x.Type, Parent: s.parentKey, Status: "would-verify"})
				continue
			}
			item := Item{Task: s.task.Short, Title: s.task.Title, Type: s.typ, Status: "would-create", Parent: s.parentKey}
			if p := inRun[s.parentTask]; p != nil {
				item.Parent = "(new issue of " + p.task.Short + ")"
			}
			item.Payload = toPayload(payloadOf(s, s.parentKey))
			out.Pushed = append(out.Pushed, item)
		}
		res.Out = out
		return res, nil
	}

	// Steps 6 to 9, one task at a time, parents first. The first failure stops
	// the run; what was created stays linked.
	keys := map[string]string{}
	failed := false
	stop := func(i int, s *pushStep, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		note("task %s: %s", s.task.Short, msg)
		failed = true
		for _, r := range steps[i:] {
			item := Item{Task: r.task.Short, Title: r.task.Title, Type: r.typ, Status: "not-pushed"}
			if r == s {
				item.Error = msg
			}
			out.NotPushed = append(out.NotPushed, item)
		}
	}
	var held *Lock
	release := func() { held.Release(); held = nil }
	defer release()
	for i, s := range steps {
		release() // the previous task's lock, held through its step 9
		parentKey := s.parentKey
		if s.parentTask != "" {
			parentKey = keys[s.parentTask]
		}
		item := Item{Task: s.task.Short, Title: s.task.Title, Type: s.typ, Parent: parentKey}

		// Step 5b: the task's lock, so a push that finds an intent without a
		// link knows its writer is dead.
		lk, err := tryPushLock(ctx, in.CommonDir, s.task.ID)
		if errors.Is(err, errPushBusy) {
			stop(i, s, "another push of this task is under way; not creating a second issue")
			break
		}
		if err != nil {
			stop(i, s, "lock: %v", err)
			break
		}
		held = lk
		cur, err := in.Store.Task(ctx, s.task.ID)
		if err != nil {
			stop(i, s, "%v", err)
			break
		}
		if s.resume {
			// Recheck on the fresh log with the selection's predicate: a key
			// and ParentKey check alone passes an unlink plus a relink to the
			// same key. Every resume step adds exactly one item.
			pk, marker, still, err := attachIncomplete(ctx, in, cur, func(id string) (store.Task, bool) {
				p, err := in.Store.Task(ctx, id)
				return p, err == nil
			})
			if err != nil {
				stop(i, s, "%v", err)
				break
			}
			x := cur.External
			if !still {
				sk := Item{Task: s.task.Short, Title: s.task.Title, Status: "skipped"}
				if x != nil {
					keys[s.task.ID] = x.Key
					sk.Key, sk.Type = x.Key, x.Type
				}
				out.Skipped = append(out.Skipped, sk)
				continue
			}
			s.parentKey, s.marker = pk, marker
			keys[s.task.ID] = x.Key
			item.Key, item.URL, item.Type, item.Parent = x.Key, x.URL, x.Type, s.parentKey
			status, rerr := pushResume(ctx, in, s, cur)
			item.Status = status
			out.Pushed = append(out.Pushed, item)
			if rerr != nil {
				out.Pushed[len(out.Pushed)-1].Error = rerr.Error()
				note("task %s: %s: %v", s.task.Short, status, rerr)
				failed = true
				for _, r := range steps[i+1:] {
					out.NotPushed = append(out.NotPushed, Item{Task: r.task.Short, Title: r.task.Title, Type: r.typ, Status: "not-pushed"})
				}
				break
			}
			continue
		}
		if cur.External != nil {
			keys[s.task.ID] = cur.External.Key
			out.Skipped = append(out.Skipped, Item{Task: s.task.Short, Title: s.task.Title, Key: cur.External.Key, Type: cur.External.Type, Status: "skipped"})
			continue
		}

		// Steps 6 and 7: the intent, and a retry's search for what it made.
		log, err := in.Store.Events(ctx, s.task.ID)
		if err != nil {
			stop(i, s, "%v", err)
			break
		}
		intent, intentAt, retry := pushIntent(log, in.Link)
		// Every Create attempt first appends a fresh intent, under the task's
		// lock, so Settle runs from the latest attempt.
		appendIntent := func() error {
			ev, err := store.NewEvent(store.KindTrackerPush, store.TrackerPushData{
				Marker: s.marker, Kind: in.Link.Kind, Host: in.Link.Host, Project: in.Link.Project,
			})
			if err != nil {
				return err
			}
			_, err = in.Store.Update(ctx, s.task.ID, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
				if cur.External != nil {
					return nil, errors.New("the task was linked during the push")
				}
				return []store.Event{ev}, nil
			})
			return err
		}
		if !retry {
			if err := appendIntent(); err != nil {
				stop(i, s, "record the intent: %v", err)
				break
			}
		} else {
			refs, err := in.Tracker.Search(ctx, tracker.Query{Labels: []string{intent.Marker}, Limit: 3})
			if errors.Is(err, tracker.ErrUnsupported) {
				stop(i, s, "an earlier push may have created an issue, and this tracker cannot search for it by %s; not creating another", intent.Marker)
				break
			}
			if err != nil {
				stop(i, s, "search for %s: %v", intent.Marker, err)
				break
			}
			if len(refs) > 1 {
				stop(i, s, "%d issues carry %s; link the right one with rig task link", len(refs), intent.Marker)
				break
			}
			if len(refs) == 1 {
				found := tracker.Issue{Key: refs[0].Key, URL: refs[0].URL, Type: refs[0].Type}
				if err := in.CheckKey("search result", found.Key); err != nil {
					stop(i, s, "%v", err)
					break
				}
				if is, err := in.Tracker.Issue(ctx, found.Key); err == nil && strings.EqualFold(is.Key, found.Key) {
					found = is
				} else {
					found.Rev = ""
				}
				// A found issue may never have been attached: record the
				// pending attach, so the next push resumes it.
				attach := ""
				if caps.Parent {
					attach = parentKey
				}
				if err := pushRecord(ctx, in, s, nil, found, found.Rev != "", "", attach); err != nil {
					stop(i, s, "found %s but could not link it: %v", found.Key, err)
					break
				}
				keys[s.task.ID] = found.Key
				item.Key, item.URL, item.Type, item.Status = found.Key, found.URL, found.Type, "linked"
				out.Pushed = append(out.Pushed, item)
				continue
			}
			// Zero hits: the earlier push made nothing, or the tracker does
			// not list it yet.
			if age := in.Now().Sub(intentAt); age < Settle {
				stop(i, s, "an earlier push ended %s ago; the tracker may not list its issue yet; re-run after %s",
					age.Round(time.Second), intentAt.Add(Settle).UTC().Format(time.RFC3339))
				break
			}
			note("warning: task %s: no issue carries %s, so creating one; a duplicate is possible if the tracker was slow to list the earlier one", s.task.Short, intent.Marker)
			if err := appendIntent(); err != nil {
				stop(i, s, "record the intent: %v", err)
				break
			}
		}

		// Step 8: create.
		ni := payloadOf(s, parentKey)
		issue, cerr := in.Tracker.Create(ctx, ni)
		if cerr != nil {
			if issue.Key == "" {
				stop(i, s, "create: %v", cerr)
				break
			}
			// The issue exists. Link it, so a re-run does not make another.
			item.Key, item.URL, item.Status, item.Error = issue.Key, issue.URL, "created-with-error", cerr.Error()
			if errors.Is(cerr, tracker.ErrNotAttached) {
				item.Status = "created-not-attached"
			}
			if err := in.CheckKey("created issue", issue.Key); err != nil {
				stop(i, s, "%v", err)
				break
			}
			if err := pushRecord(ctx, in, s, &ni, issue, issue.Rev != "", "", parentKey); err != nil {
				stop(i, s, "created %s (%v) but could not link it: %v", issue.Key, cerr, err)
				break
			}
			keys[s.task.ID] = issue.Key
			out.Pushed = append(out.Pushed, item)
			note("task %s: created %s, but: %v", s.task.Short, issue.Key, cerr)
			failed = true
			for _, r := range steps[i+1:] {
				out.NotPushed = append(out.NotPushed, Item{Task: r.task.Short, Title: r.task.Title, Type: r.typ, Status: "not-pushed"})
			}
			break
		}
		// Step 9: record.
		if err := in.CheckKey("created issue", issue.Key); err != nil {
			stop(i, s, "%v", err)
			break
		}
		if err := pushRecord(ctx, in, s, &ni, issue, true, parentKey, ""); err != nil {
			stop(i, s, "created %s but could not link it: %v; a re-run finds it by %s", issue.Key, err, s.marker)
			break
		}
		keys[s.task.ID] = issue.Key
		item.Key, item.URL, item.Status = issue.Key, issue.URL, "created"
		if issue.Type != "" {
			item.Type = issue.Type
		}
		out.Pushed = append(out.Pushed, item)
	}
	res.Out, res.Failed = out, failed
	return res, nil
}
