// Package tracker is the boundary to issues, changes and CI. jjjunior does not
// talk to GitLab or GitHub itself: it asks the harness, which uses whatever CLI
// or MCP server the user has set up.
package tracker

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Issue is an issue on the service.
type Issue struct {
	Repo      string // full path, e.g. group/project or owner/repo
	Number    int
	Title     string
	Body      string
	URL       string
	Closed    bool
	Assignees []string
	Labels    []string
}

// ID names an issue across repositories.
func (i Issue) ID() string { return fmt.Sprintf("%s#%d", i.Repo, i.Number) }

// Eligible reports whether jjjunior should handle the issue.
func (i Issue) Eligible(assignee, label string) bool {
	equal := func(want string) func(string) bool {
		return func(got string) bool { return strings.EqualFold(got, want) }
	}
	return !i.Closed && slices.ContainsFunc(i.Assignees, equal(assignee)) && slices.ContainsFunc(i.Labels, equal(label))
}

// Comment is an issue comment or an unresolved review comment. The agent is told
// to leave out system notes, bots and people without write access to the
// repository, which nothing here can check: anything returned can steer an agent.
type Comment struct {
	Author    string
	Own       bool // written by the signed-in user, which jjjunior posts as
	Body      string
	Where     string // e.g. "src/a.go:12"; empty for issue comments
	CreatedAt time.Time
}

// Change is a merge request or pull request.
type Change struct {
	Number int
	URL    string
	Head   string // commit SHA
	// SourceRepo is the full path of the repository the source branch is in.
	SourceRepo string
}

// Repo is what is needed to clone a repository and branch off it.
type Repo struct {
	// CloneURLs are the URLs to clone from, tried in order: the SSH URL
	// first, then the HTTPS one. A repository reachable only over one of the
	// two is still cloned.
	CloneURLs     []string
	DefaultBranch string
}

// CI is the combined result of every pipeline or check on a commit.
type CI struct {
	State CIState
	Logs  string // log tails of the failed jobs
}

// CIState says how far CI got on a commit.
type CIState string

// The states of CI.
const (
	CINone    CIState = "none"
	CIRunning CIState = "running"
	CIPassed  CIState = "passed"
	CIFailed  CIState = "failed"
	CIBlocked CIState = "blocked" // CI waits for a person; Logs says why
)

// The board columns mirrored onto, for services that have them.
const (
	InProgress = "In progress"
	InReview   = "In review"
)

// Query is what one check for work asks about.
type Query struct {
	Assignee string // empty: the signed-in user
	Label    string
	Scope    string
	Watch    []Issue // issues to report on even if they no longer match; Repo and Number
}

// Found is an open issue that matched, with what its lane is inferred from. Of
// each comment only the last line is filled in, which is where a marker is.
type Found struct {
	Issue
	Change   *Change // the open change of the issue's branch, or nil
	Comments []Comment
}

// Snapshot is the answer to a Query.
type Snapshot struct {
	User    string // the signed-in user
	Issues  []Found
	Watched []Issue // the watched issues that could be read
}

// Details is everything a run needs to know about an issue.
type Details struct {
	Title, Body string
	Repo        Repo
	Change      *Change
	// MergedHead is the head commit of the branch's latest change merged into
	// the default branch, or empty if there is none.
	MergedHead string
	Comments   []Comment // oldest first
}

// Tracker is what the loop needs of the service.
type Tracker interface {
	// Poll finds the open issues in scope with the assignee and label.
	Poll(ctx context.Context, q Query) (Snapshot, error)
	// Look reads one issue in full. With a column, it also moves the issue's card.
	Look(ctx context.Context, issue Issue, column string) (Details, error)
	// Open finds or creates the draft change that closes the issue.
	Open(ctx context.Context, issue Issue, branch, base string) (Change, error)
	// CI waits for CI on the change's head commit and reports how it ended.
	CI(ctx context.Context, repo string, change Change) (CI, error)
	// Comment posts body on the issue. With a column, it also moves the card.
	Comment(ctx context.Context, issue Issue, body, column string) error
}
