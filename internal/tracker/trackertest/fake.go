// This file holds an in-memory tracker.Tracker for tests. It makes no
// network call and holds no credential.

package trackertest

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"github.com/AindriuB/rig/internal/tracker"
)

// Tracker is an in-memory tracker seeded with issues.
type Tracker struct {
	mu       sync.Mutex
	caps     tracker.Caps
	issues   map[string]*tracker.Issue
	order    []string
	statuses map[string]bool
	rev      int

	// Err, when set, is returned by every method. Set it to ErrAuth or a
	// transient error to test how a caller handles a failing tracker.
	Err error

	// Project is what CheckProject returns; nil means the fake cannot check.
	Project *tracker.ProjectInfo

	// ProjectErr, when set, is returned by CheckProject alone; every other
	// method works.
	ProjectErr error

	// Types is what IssueTypes returns; empty means ErrUnsupported.
	Types []tracker.IssueType

	// FailCreateN, when above zero, makes the Nth Create call (counting
	// every call, from 1) return CreateErr.
	FailCreateN int
	// CreateErr is the error for the FailCreateN-th call; nil means a
	// generic error.
	CreateErr error

	// Created records the NewIssue of every successful Create call.
	Created []tracker.NewIssue

	creates int

	// CreateAttachFailN, when above zero, makes the Nth Create call (counting
	// every call, from 1) create the issue with no parent and return it with
	// an error wrapping tracker.ErrNotAttached.
	CreateAttachFailN int
	// FailCreateReadN, when above zero, makes that Create call create the
	// issue, parent included, and return it with CreateReadErr.
	FailCreateReadN int
	// CreateReadErr is that call's error; nil means a generic error.
	CreateReadErr error

	// AttachErr, when set, is returned by AttachParent after it is recorded.
	AttachErr error
	// Attached records every AttachParent call.
	Attached []AttachCall
	// IssueCalls records the key of every Issue call.
	IssueCalls []string
	// OnIssue, when set, runs at the start of every Issue call, with no
	// lock held.
	OnIssue func(key string)

	// Comments records every successful Comment call.
	Comments []CommentCall
	// StatusCalls records every successful SetStatus call.
	StatusCalls []StatusCall
}

// CommentCall is one recorded Comment call.
type CommentCall struct {
	Key     string
	Comment tracker.Comment
}

// AttachCall is one recorded AttachParent call.
type AttachCall struct {
	Key, Parent string
}

// StatusCall is one recorded SetStatus call.
type StatusCall struct {
	Key, Status string
}

var (
	_ tracker.Tracker        = (*Tracker)(nil)
	_ tracker.ProjectChecker = (*Tracker)(nil)
	_ tracker.ParentAttacher = (*Tracker)(nil)
)

// New returns a fake with the given capabilities, issues and known statuses.
func New(caps tracker.Caps, issues []tracker.Issue, statuses []string) *Tracker {
	t := &Tracker{
		caps:     caps,
		issues:   map[string]*tracker.Issue{},
		statuses: map[string]bool{},
	}
	for _, s := range statuses {
		t.statuses[s] = true
	}
	for _, is := range issues {
		t.rev++
		is.Rev = strconv.Itoa(t.rev)
		t.issues[is.Key] = &is
		t.order = append(t.order, is.Key)
	}
	return t
}

// Capabilities returns the configured capabilities.
func (t *Tracker) Capabilities(_ context.Context) (tracker.Caps, error) {
	if t.Err != nil {
		return tracker.Caps{}, t.Err
	}
	return t.caps, nil
}

// CheckProject returns Project, or ErrUnsupported when it is nil.
func (t *Tracker) CheckProject(_ context.Context) (tracker.ProjectInfo, error) {
	if t.Err != nil {
		return tracker.ProjectInfo{}, t.Err
	}
	if t.ProjectErr != nil {
		return tracker.ProjectInfo{}, t.ProjectErr
	}
	if t.Project == nil {
		return tracker.ProjectInfo{}, tracker.ErrUnsupported
	}
	return *t.Project, nil
}

func ref(is *tracker.Issue) tracker.IssueRef {
	return tracker.IssueRef{Key: is.Key, URL: is.URL, Title: is.Title, Type: is.Type}
}

func (t *Tracker) get(key string) (*tracker.Issue, error) {
	if err := tracker.ValidateKey(key); err != nil {
		return nil, err
	}
	is, ok := t.issues[key]
	if !ok {
		return nil, fmt.Errorf("issue %q: %w", key, tracker.ErrNotFound)
	}
	return is, nil
}

// Issue returns a copy of the issue.
func (t *Tracker) Issue(_ context.Context, key string) (tracker.Issue, error) {
	if t.Err != nil {
		return tracker.Issue{}, t.Err
	}
	if t.OnIssue != nil {
		t.OnIssue(key)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.IssueCalls = append(t.IssueCalls, key)
	is, err := t.get(key)
	if err != nil {
		return tracker.Issue{}, err
	}
	return *is, nil
}

// Search returns issues carrying every label in q.Labels, up to q.Limit. The
// fake ignores q.Text.
func (t *Tracker) Search(_ context.Context, q tracker.Query) ([]tracker.IssueRef, error) {
	if t.Err != nil {
		return nil, t.Err
	}
	if !t.caps.Search {
		return nil, fmt.Errorf("search: %w", tracker.ErrUnsupported)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []tracker.IssueRef
	for _, k := range t.order {
		is := t.issues[k]
		if !hasAll(is.Labels, q.Labels) {
			continue
		}
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
		out = append(out, ref(is))
	}
	return out, nil
}

func hasAll(have, want []string) bool {
	for _, w := range want {
		found := false
		for _, h := range have {
			if h == w {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Children returns the issues whose Parent is key.
func (t *Tracker) Children(_ context.Context, key string) ([]tracker.IssueRef, error) {
	if t.Err != nil {
		return nil, t.Err
	}
	if !t.caps.Children {
		return nil, fmt.Errorf("children: %w", tracker.ErrUnsupported)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.get(key); err != nil {
		return nil, err
	}
	var out []tracker.IssueRef
	for _, k := range t.order {
		is := t.issues[k]
		if is.Parent != nil && is.Parent.Key == key {
			out = append(out, ref(is))
		}
	}
	return out, nil
}

// Comment records the comment and returns a generated id.
func (t *Tracker) Comment(_ context.Context, key string, c tracker.Comment) (tracker.CommentResult, error) {
	if t.Err != nil {
		return tracker.CommentResult{}, t.Err
	}
	if !t.caps.Comment {
		return tracker.CommentResult{}, fmt.Errorf("comment: %w", tracker.ErrUnsupported)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.get(key); err != nil {
		return tracker.CommentResult{}, err
	}
	t.Comments = append(t.Comments, CommentCall{Key: key, Comment: c})
	id := strconv.Itoa(len(t.Comments))
	return tracker.CommentResult{ID: id, URL: "fake://" + key + "/comment/" + id}, nil
}

// SetStatus moves the issue to status and bumps its Rev when the status
// changes. A status the fake was not given returns ErrNoTransition.
func (t *Tracker) SetStatus(_ context.Context, key, status string) (tracker.StatusResult, error) {
	if t.Err != nil {
		return tracker.StatusResult{}, t.Err
	}
	if !t.caps.SetStatus {
		return tracker.StatusResult{}, fmt.Errorf("set status: %w", tracker.ErrUnsupported)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	is, err := t.get(key)
	if err != nil {
		return tracker.StatusResult{}, err
	}
	if !t.statuses[status] {
		return tracker.StatusResult{}, fmt.Errorf("status %q: %w", status, tracker.ErrNoTransition)
	}
	res := tracker.StatusResult{From: is.Status, To: status, Changed: is.Status != status}
	if res.Changed {
		t.rev++
		is.Status = status
		is.Rev = strconv.Itoa(t.rev)
	}
	t.StatusCalls = append(t.StatusCalls, StatusCall{Key: key, Status: status})
	return res, nil
}

// Create stores a new issue in memory and records ni in Created.
func (t *Tracker) Create(_ context.Context, ni tracker.NewIssue) (tracker.Issue, error) {
	if t.Err != nil {
		return tracker.Issue{}, t.Err
	}
	if !t.caps.Create {
		return tracker.Issue{}, fmt.Errorf("create: %w", tracker.ErrUnsupported)
	}
	if ni.ParentKey != "" {
		if err := tracker.ValidateKey(ni.ParentKey); err != nil {
			return tracker.Issue{}, err
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.creates++
	if t.FailCreateN > 0 && t.creates == t.FailCreateN {
		if t.CreateErr != nil {
			return tracker.Issue{}, t.CreateErr
		}
		return tracker.Issue{}, fmt.Errorf("create %d: injected failure", t.creates)
	}
	var parent *tracker.IssueRef
	// When CreateAttachFailN hits, the issue is made but not attached.
	if ni.ParentKey != "" && (t.CreateAttachFailN <= 0 || t.creates != t.CreateAttachFailN) {
		p, err := t.get(ni.ParentKey)
		if err != nil {
			return tracker.Issue{}, err
		}
		r := ref(p)
		parent = &r
	}
	t.rev++
	key := "NEW-" + strconv.Itoa(len(t.order)+1)
	for t.issues[key] != nil {
		key += "x"
	}
	is := &tracker.Issue{
		Key:         key,
		URL:         "fake://" + key,
		Title:       ni.Title,
		Description: ni.Body,
		Acceptance:  append([]string(nil), ni.Acceptance...),
		Labels:      append([]string(nil), ni.Labels...),
		Type:        ni.Type,
		Parent:      parent,
		Rev:         strconv.Itoa(t.rev),
	}
	t.issues[key] = is
	t.order = append(t.order, key)
	t.Created = append(t.Created, ni)
	if ni.ParentKey != "" && t.CreateAttachFailN > 0 && t.creates == t.CreateAttachFailN {
		return *is, fmt.Errorf("issue %s created but not attached to %s: %w", key, ni.ParentKey, tracker.ErrNotAttached)
	}
	if t.FailCreateReadN > 0 && t.creates == t.FailCreateReadN {
		err := t.CreateReadErr
		if err == nil {
			err = fmt.Errorf("create %d: injected read-back failure", t.creates)
		}
		out := *is
		out.Rev = ""
		return out, err
	}
	return *is, nil
}

// AttachParent records the call, then sets the issue's parent. AttachErr
// makes it fail instead, changing nothing.
func (t *Tracker) AttachParent(_ context.Context, key, parent string) error {
	if t.Err != nil {
		return t.Err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Attached = append(t.Attached, AttachCall{Key: key, Parent: parent})
	if t.AttachErr != nil {
		return t.AttachErr
	}
	is, err := t.get(key)
	if err != nil {
		return err
	}
	p, err := t.get(parent)
	if err != nil {
		return err
	}
	r := ref(p)
	is.Parent = &r
	t.rev++
	is.Rev = strconv.Itoa(t.rev)
	return nil
}

// Plain wraps a fake so that it is not a ParentAttacher.
type Plain struct{ tracker.Tracker }

// SetTitle changes the issue's title as a person on the tracker would.
func (t *Tracker) SetTitle(key, title string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	is, err := t.get(key)
	if err != nil {
		return err
	}
	is.Title = title
	t.rev++
	is.Rev = strconv.Itoa(t.rev)
	return nil
}

// SetForeign moves the issue under a parent the fake cannot represent as
// Parent, such as one in another repository: Parent is cleared and Foreign
// set.
func (t *Tracker) SetForeign(key, foreign string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	is, err := t.get(key)
	if err != nil {
		return err
	}
	is.Parent, is.Foreign = nil, foreign
	t.rev++
	is.Rev = strconv.Itoa(t.rev)
	return nil
}

// IssueTypes returns Types, or ErrUnsupported when it is empty.
func (t *Tracker) IssueTypes(_ context.Context) ([]tracker.IssueType, error) {
	if t.Err != nil {
		return nil, t.Err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.Types) == 0 {
		return nil, fmt.Errorf("issue types: %w", tracker.ErrUnsupported)
	}
	return append([]tracker.IssueType(nil), t.Types...), nil
}
