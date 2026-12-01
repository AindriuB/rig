// Package tracker is the port between rig's commands and an issue tracker.
// Its types are neutral: nothing here names Jira, GitHub or GitLab. An adapter
// (tracker/exec, jira, github, gitlab, fake) implements Tracker for one
// tracker and translates that tracker's vocabulary into these types.
//
// Every adapter must guarantee:
//   - Its tests make no network call; they run against a stub, a recorded
//     response or a fake process.
//   - No token, password or Authorization header appears in a returned error,
//     a log line or a test failure message.
//   - Create validates NewIssue.ParentKey with ValidateKey before any write.
//   - A method the tracker lacks returns ErrUnsupported and Capabilities
//     reports false for it.
//   - Errors wrap the port sentinels with %w, so errors.Is works.
//   - It passes trackertest.Run.
package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tracker is what rig needs from an issue tracker.
type Tracker interface {
	// Capabilities reports which methods and features the tracker supports.
	// It contacts the tracker, so it returns ErrAuth when the login does not
	// work.
	Capabilities(ctx context.Context) (Caps, error)
	// Issue returns one issue. It returns ErrNotFound for an unknown key.
	Issue(ctx context.Context, key string) (Issue, error)
	// Search returns issues matching q. It returns ErrUnsupported when
	// Caps.Search is false.
	Search(ctx context.Context, q Query) ([]IssueRef, error)
	// Children returns the issues directly under key. It returns
	// ErrUnsupported when Caps.Children is false.
	Children(ctx context.Context, key string) ([]IssueRef, error)
	// Comment adds a comment to an issue. It returns ErrUnsupported when
	// Caps.Comment is false.
	Comment(ctx context.Context, key string, c Comment) (CommentResult, error)
	// SetStatus moves an issue to status. It returns ErrUnsupported when
	// Caps.SetStatus is false, and ErrNoTransition for a status the tracker
	// cannot reach.
	SetStatus(ctx context.Context, key, status string) (StatusResult, error)
	// Create makes a new issue and returns it, including Key, URL and Rev.
	// It calls ValidateKey on ni.ParentKey when set, before any write. It
	// returns ErrUnsupported when Caps.Create is false. When the write
	// succeeded but a follow-up read failed, Create returns an Issue carrying
	// the created Key and URL (Rev may be empty) together with a non-nil
	// error; a caller must record that Key rather than create again.
	Create(ctx context.Context, ni NewIssue) (Issue, error)
	// IssueTypes lists the project's issue types with their hierarchy
	// levels. It returns ErrUnsupported when the project has no issue types.
	IssueTypes(ctx context.Context) ([]IssueType, error)
}

// NewIssue is an issue to create.
type NewIssue struct {
	// Type is an issue type name, as IssueTypes lists it.
	Type, Title string
	// Body is Markdown; the adapter converts it to the tracker's markup.
	Body       string
	Acceptance []string
	Labels     []string
	// ParentKey is the key of the parent issue; empty for none.
	ParentKey string
}

// IssueType is one issue type of a project.
type IssueType struct {
	Name string `json:"name"`
	// Level places the type in the hierarchy: a higher Level is higher. Nil
	// means the tracker puts no level on this type, so no level check
	// applies.
	Level *int `json:"level"`
}

// ParentAttacher is an optional interface: a tracker whose hierarchy link is
// a separate write from the create can attach an existing issue to a parent.
// Callers type-assert for it.
type ParentAttacher interface {
	// AttachParent makes the issue key a child of the issue parent.
	AttachParent(ctx context.Context, key, parent string) error
}

// ProjectChecker is an optional interface: a tracker that can check the
// project it is configured for. Callers type-assert for it; a tracker that
// lacks it, or returns ErrUnsupported, has nothing to report.
type ProjectChecker interface {
	// CheckProject reports whether the configured project exists and whether
	// it has no issues yet. A missing project is Exists false with no error.
	CheckProject(ctx context.Context) (ProjectInfo, error)
}

// ProjectInfo is the outcome of CheckProject.
type ProjectInfo struct {
	Key    string `json:"key"`
	Exists bool   `json:"exists"`
	// Empty is true when the project exists and holds no issue.
	Empty bool `json:"empty"`
}

var (
	// ErrUnsupported reports that the tracker lacks the method called.
	ErrUnsupported = errors.New("tracker does not support this")
	// ErrNotFound reports that no such issue exists.
	ErrNotFound = errors.New("issue not found")
	// ErrNoTransition reports a status the tracker cannot move the issue to.
	ErrNoTransition = errors.New("no transition to that status")
	// ErrAuth reports missing or rejected credentials. Its wrapping error
	// must never carry the credential.
	ErrAuth = errors.New("tracker authentication failed")
	// ErrNotAttached reports that Create made the issue (the returned Issue
	// carries its Key) but could not attach it to ni.ParentKey. A caller may
	// retry the attach with ParentAttacher.
	ErrNotAttached = errors.New("issue created but not attached to its parent")
)

// MaxKeyLen is the longest key, in bytes, that ValidateKey accepts.
const MaxKeyLen = 256

// ValidateKey checks that key is non-empty, is valid UTF-8, is at most
// MaxKeyLen bytes, and has none of: whitespace, control or Unicode format
// characters (category Cf, such as U+200B or U+FEFF), '/', '?', '#', '%', or
// "..". Those would change meaning in a URL path or query. Every adapter must
// call ValidateKey on every key before it uses the key. Adapters add their own
// rules.
func ValidateKey(key string) error {
	if key == "" {
		return errors.New("issue key is empty")
	}
	if len(key) > MaxKeyLen {
		return fmt.Errorf("issue key is longer than %d bytes", MaxKeyLen)
	}
	if !utf8.ValidString(key) {
		return errors.New("issue key is not valid UTF-8")
	}
	if strings.Contains(key, "..") {
		return errors.New("issue key contains \"..\"")
	}
	for _, r := range key {
		switch {
		case unicode.IsSpace(r) || unicode.IsControl(r):
			return fmt.Errorf("issue key contains whitespace or a control character (%U)", r)
		case unicode.Is(unicode.Cf, r):
			return fmt.Errorf("issue key contains a format character (%U)", r)
		case strings.ContainsRune("/?#%", r):
			return fmt.Errorf("issue key contains %q", r)
		}
	}
	return nil
}

// Issue is one tracker issue in rig's neutral shape.
type Issue struct {
	Key         string    `json:"key"`
	URL         string    `json:"url"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Acceptance  []string  `json:"acceptance"`
	Priority    string    `json:"priority"`
	Assignee    string    `json:"assignee"`
	Labels      []string  `json:"labels"`
	Type        string    `json:"type"`
	Status      string    `json:"status"`
	Parent      *IssueRef `json:"parent"`
	// Foreign names a parent the adapter cannot give as Parent, such as one
	// in another repository (owner/repo#12). Parent stays nil.
	Foreign string `json:"foreign,omitempty"`
	// Rev changes whenever the issue changes on the tracker, including a
	// status change.
	Rev string `json:"rev"`
}

// IssueRef is a short reference to an issue.
type IssueRef struct {
	Key   string `json:"key"`
	URL   string `json:"url"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// Caps says what a tracker supports.
type Caps struct {
	Parent    bool `json:"parent"`
	Children  bool `json:"children"`
	Types     bool `json:"types"`
	Search    bool `json:"search"`
	Comment   bool `json:"comment"`
	SetStatus bool `json:"setStatus"`
	// Create is true when Create works.
	Create bool `json:"create"`
	// Levels names the tracker's issue hierarchy, top first (for example
	// epic, story, task). It is empty for a flat tracker.
	Levels []string `json:"levels"`
}

// Query selects issues for Search.
type Query struct {
	// Text is a tracker-native query, such as JQL.
	Text   string   `json:"text"`
	Labels []string `json:"labels"`
	// Limit caps the result count; 0 means the adapter's default.
	Limit int `json:"limit"`
}

// Comment is a comment to post. Body is Markdown; the adapter converts it to
// the tracker's markup.
type Comment struct {
	Body string `json:"body"`
}

// CommentResult identifies the comment Comment created.
type CommentResult struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// StatusResult is the outcome of SetStatus.
type StatusResult struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Changed bool   `json:"changed"`
}
