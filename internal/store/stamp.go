package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Created returns the first event of a new task log, stamped with seq 1, a
// fresh ULID (which becomes the task's id) and a short id that taken does not
// report in use.
func (o Options) Created(n NewTask, taken func(string) bool) (Event, error) {
	o = o.WithDefaults()
	if n.Slug == "" {
		return Event{}, errors.New("new task: slug is empty")
	}
	if n.Initial == "" {
		return Event{}, errors.New("new task: initial state is empty")
	}
	if err := checkParent(n.SnapshotParent); err != nil {
		return Event{}, fmt.Errorf("new task: %w", err)
	}
	now := o.Now().UTC().Round(0)
	id := NewULID(now)
	d := CreatedData{
		Short: ShortID(TaskPrefix, id, taken), Slug: n.Slug, Title: n.Title,
		Body: n.Body, Branch: n.Branch, Fields: n.Fields, Workflow: n.Workflow,
		State: n.Initial, Parent: n.Parent,
	}
	if x := n.External; x != nil {
		if x.Kind == "" || x.Key == "" {
			return Event{}, errors.New("new task: external link has no kind or key")
		}
		d.External = &ExternalData{
			Kind: x.Kind, Host: strings.ToLower(x.Host), Project: x.Project, Key: x.Key, URL: x.URL,
			Type: x.Type, Owned: x.Owned, ParentKey: x.ParentKey,
		}
		if n.Snapshot != nil {
			at := x.SyncedAt
			if at.IsZero() {
				at = now
			}
			d.Snapshot = &TrackerSyncData{At: at, Rev: x.Rev, Values: n.Snapshot, Parent: n.SnapshotParent}
		}
	}
	if n.BranchTemplate != "" {
		key := ""
		if n.External != nil {
			key = n.External.Key
		}
		d.Branch = ExpandBranch(n.BranchTemplate, d.Short, n.Slug, id, key)
		if !ValidBranch(d.Branch) {
			return Event{}, fmt.Errorf("new task: branch template %q gives %q, which is not a valid branch name", n.BranchTemplate, d.Branch)
		}
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return Event{}, fmt.Errorf("new task: %w", err)
	}
	return Event{V: Version, ID: id, Seq: 1, Time: now, Actor: o.Actor, Kind: KindCreated, Data: raw, Cause: o.cause(), Once: o.Once}, nil
}

// checkParent refuses a snapshot's parent that ValidTrackerParent refuses.
func checkParent(p *TrackerParent) error {
	if p != nil && !ValidTrackerParent(*p) {
		return errors.New("bad tracker parent: no kind or child, or both an issue and a foreign one")
	}
	return nil
}

// cause returns a copy of o.Cause, or nil.
func (o Options) cause() *Cause {
	if o.Cause == nil {
		return nil
	}
	c := *o.Cause
	return &c
}

// Stamp prepares events an Update callback returned for appending to log.
// It fills V, ID, Seq, Time and Actor; gives a new finding or note its id
// (the event's id), a short id unique within the log and, for a finding, the
// default key when it has none; and writes a finding-status event's finding
// as the full id. It refuses an unknown kind, a created event, a payload
// that is malformed or names a finding that does not exist, and any eval or
// claim event the fold would skip (stale claim id, reused claim or eval id).
func (o Options) Stamp(log []Event, events []Event) ([]Event, error) {
	o = o.WithDefaults()
	task, findings, notes, _ := Fold(log)
	linked := task.External != nil
	claim := ""
	if task.Claim != nil {
		claim = task.Claim.ID
	}
	evalShort := map[string]bool{}
	evalID := map[string]bool{}
	for _, x := range task.Evals {
		evalShort[x.Short] = true
		evalID[x.ID] = true
	}
	// Every claim id the task has used; the fold skips a reused one.
	claimIDs := map[string]bool{}
	for _, e := range log {
		if e.Kind != KindClaim {
			continue
		}
		var d ClaimData
		if json.Unmarshal(e.Data, &d) == nil && d.ID != "" {
			claimIDs[d.ID] = true
		}
	}
	findingShort := map[string]bool{}
	for _, f := range findings {
		findingShort[f.Short] = true
	}
	noteShort := map[string]bool{}
	for _, n := range notes {
		noteShort[n.Short] = true
	}
	seq := 0
	for _, e := range log {
		seq = max(seq, e.Seq)
	}

	now := o.Now().UTC().Round(0)
	out := make([]Event, 0, len(events))
	for _, e := range events {
		seq++
		e.V, e.ID, e.Seq, e.Time, e.Actor = Version, NewULID(now), seq, now, o.Actor
		e.Cause = o.cause()
		e.Once = o.Once
		var err error
		switch e.Kind {
		case KindTransition:
			err = check(e, func(d *TransitionData) error {
				if d.To == "" {
					return errors.New("no target state")
				}
				return fenced(d.Claim, claim)
			})
		case KindField:
			err = check(e, func(d *FieldData) error {
				if d.Name == "" {
					return errors.New("no field name")
				}
				if _, ok := d.Value.(string); !ok && (d.Name == "title" || d.Name == "body") {
					return fmt.Errorf("%s must be a string", d.Name)
				}
				return nil
			})
		case KindCount:
			err = check(e, func(d *CountData) error {
				if d.Counter == "" {
					return errors.New("no counter name")
				}
				return fenced(d.Claim, claim)
			})
		case KindParent:
			err = check(e, func(*ParentData) error { return nil })
		case KindExternal:
			e.Data, err = rewrite(e, func(d *ExternalData) error {
				if d.Kind == "" && d.Key == "" {
					if !linked {
						return errors.New("clearing a link: task is not linked")
					}
					linked = false
					return nil
				}
				if d.Kind == "" || d.Key == "" {
					return errors.New("no kind or key")
				}
				linked = true
				d.Host = strings.ToLower(d.Host)
				return nil
			})
		case KindTrackerSync:
			e.Data, err = rewrite(e, func(d *TrackerSyncData) error {
				if !linked {
					return errors.New("task is not linked")
				}
				if d.At.IsZero() {
					d.At = now
				}
				return checkParent(d.Parent)
			})
		case KindTrackerReport:
			e.Data, err = rewrite(e, func(d *TrackerReportData) error {
				if !linked {
					return errors.New("task is not linked")
				}
				if !validReport(*d) {
					return errors.New("no kind or key, or nothing sent")
				}
				if d.At.IsZero() {
					d.At = now
				}
				return nil
			})
		case KindTrackerPush:
			// An intent is written before the link exists, so the task need
			// not be linked.
			err = check(e, func(d *TrackerPushData) error {
				if !validPush(*d) {
					return errors.New("no marker or kind")
				}
				return nil
			})
		case KindFinding:
			e.Data, err = rewrite(e, func(d *FindingData) error {
				if d.Summary == "" {
					return errors.New("no summary")
				}
				if err := checkSha(d.Sha); err != nil {
					return err
				}
				if d.ID == "" {
					d.ID = e.ID
				}
				if d.Short == "" {
					d.Short = ShortID(FindingPrefix, d.ID, func(s string) bool { return findingShort[s] })
				}
				if d.Key == "" {
					d.Key = DefaultKey(d.Severity, d.Path, d.Summary)
				}
				findingShort[d.Short] = true
				findings = append(findings, Finding{ID: d.ID, Short: d.Short})
				return nil
			})
		case KindFindingStatus:
			e.Data, err = rewrite(e, func(d *FindingStatusData) error {
				if !validStatus(d.Status) {
					return fmt.Errorf("unknown status %q", d.Status)
				}
				i := findFinding(findings, d.Finding)
				if i < 0 {
					return fmt.Errorf("finding %q: %w", d.Finding, ErrNotFound)
				}
				d.Finding = findings[i].ID
				return checkSha(d.Sha)
			})
		case KindNote:
			e.Data, err = rewrite(e, func(d *NoteData) error {
				if d.Text == "" {
					return errors.New("no text")
				}
				if err := checkSha(d.Sha); err != nil {
					return err
				}
				if d.ID == "" {
					d.ID = e.ID
				}
				if d.Short == "" {
					d.Short = ShortID(NotePrefix, d.ID, func(s string) bool { return noteShort[s] })
				}
				noteShort[d.Short] = true
				return nil
			})
		case KindUsage:
			err = check(e, func(d *UsageData) error {
				if !ValidUsage(*d) {
					return errors.New("no source, model, session, input or output, a negative count, or more reasoning than output")
				}
				return nil
			})
		case KindEval:
			e.Data, err = rewrite(e, func(d *EvalData) error {
				if d.Stage == "" || d.Verdict == "" {
					return errors.New("no stage or verdict")
				}
				if d.Sha == "" {
					return errors.New("no sha")
				}
				if err := checkSha(d.Sha); err != nil {
					return err
				}
				if err := fenced(d.Claim, claim); err != nil {
					return err
				}
				if d.ID == "" {
					d.ID = e.ID
				}
				if evalID[d.ID] {
					return errors.New("eval id repeats an earlier eval")
				}
				evalID[d.ID] = true
				if d.Short == "" {
					d.Short = ShortID(EvalPrefix, d.ID, func(s string) bool { return evalShort[s] })
				}
				evalShort[d.Short] = true
				return nil
			})
		case KindClaim:
			e.Data, err = rewrite(e, func(d *ClaimData) error {
				switch d.Action {
				case ClaimActionClaim:
					if d.Holder == "" {
						return errors.New("no holder")
					}
					if claim != "" && d.Prev != claim {
						return ErrClaimHeld
					}
					if (claim == "" && d.Prev != "") || claimIDs[d.ID] {
						return ErrClaimSuperseded
					}
				case ClaimActionTakeOver:
					if d.Holder == "" {
						return errors.New("no holder")
					}
					if claim == "" || d.Prev != claim || claimIDs[d.ID] {
						return ErrClaimSuperseded
					}
				case ClaimActionRelease:
					if claim == "" || d.ID != claim {
						return ErrClaimSuperseded
					}
					claim = ""
					return nil
				default:
					return fmt.Errorf("unknown action %q", d.Action)
				}
				if d.ID == "" {
					d.ID = e.ID
				}
				claimIDs[d.ID] = true
				claim = d.ID
				return nil
			})
		default:
			err = errors.New("cannot be appended")
		}
		if err != nil {
			return nil, fmt.Errorf("%s event: %w", e.Kind, err)
		}
		out = append(out, e)
	}
	return out, nil
}

// fenced refuses a write that carries a claim id other than the current one.
// An empty id is unfenced.
func fenced(id, current string) error {
	if id == "" {
		return nil
	}
	return CheckClaimID(current, id)
}

// checkSha accepts an empty sha or a full lowercase hex object id.
func checkSha(s string) error {
	if s == "" {
		return nil
	}
	if len(s) != 40 && len(s) != 64 {
		return fmt.Errorf("sha %q is not 40 or 64 hex digits", s)
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("sha %q is not lowercase hex", s)
		}
	}
	return nil
}

// check decodes e's payload into a T and runs valid on it.
func check[T any](e Event, valid func(*T) error) error {
	_, err := rewrite(e, valid)
	return err
}

// rewrite decodes e's payload into a T, lets edit change it, and returns it
// encoded again.
func rewrite[T any](e Event, edit func(*T) error) (json.RawMessage, error) {
	var d T
	if err := json.Unmarshal(e.Data, &d); err != nil {
		return nil, fmt.Errorf("payload: %w", err)
	}
	if err := edit(&d); err != nil {
		return nil, err
	}
	return json.Marshal(d)
}

// SortTasks orders tasks newest first: by Created, then by id, descending.
func SortTasks(tasks []Task) {
	sort.SliceStable(tasks, func(i, j int) bool {
		if !tasks[i].Created.Equal(tasks[j].Created) {
			return tasks[i].Created.After(tasks[j].Created)
		}
		return tasks[i].ID > tasks[j].ID
	})
}

// SortNotes orders notes newest first: by Created, then by id, descending.
func SortNotes(notes []Note) {
	sort.SliceStable(notes, func(i, j int) bool {
		if !notes[i].Created.Equal(notes[j].Created) {
			return notes[i].Created.After(notes[j].Created)
		}
		return notes[i].ID > notes[j].ID
	})
}

// FilterNotes keeps the notes of kind (any kind when empty), newest first,
// and at most limit of them (all when limit is 0).
func FilterNotes(notes []Note, kind string, limit int) []Note {
	var out []Note
	for _, n := range notes {
		if kind == "" || n.Kind == kind {
			out = append(out, n)
		}
	}
	SortNotes(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
