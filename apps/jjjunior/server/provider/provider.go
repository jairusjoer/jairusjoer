// Package provider is the boundary to the services that host issues and code.
package provider

import (
	"context"
	"time"
)

// Issue is an eligible issue: assigned to the user and carrying the trigger label.
type Issue struct {
	Repo   string // full path, e.g. group/project or owner/repo
	Number int
	Title  string
	Body   string
	URL    string
	Closed bool
}

// Comment is an issue comment or an unresolved review comment. System notes are
// not comments.
type Comment struct {
	Body      string
	Where     string // e.g. "src/a.go:12"; empty for issue comments
	CreatedAt time.Time
}

// Change is a merge request or pull request.
type Change struct {
	Number int
	Head   string // commit SHA
	URL    string
}

// Repo is what is needed to clone a repository and branch off it.
type Repo struct {
	CloneURL      string
	DefaultBranch string
}

// CI is the combined result of every pipeline or check on a commit.
type CI struct {
	State CIState
	Logs  string // log tails of the failed jobs
}

// CIState says how far CI got on a commit.
type CIState string

const (
	CINone    CIState = "none"
	CIRunning CIState = "running"
	CIPassed  CIState = "passed"
	CIFailed  CIState = "failed"
)

// Provider is implemented once per service.
type Provider interface {
	Issues(ctx context.Context, scope, assignee, label string) ([]Issue, error)
	Repo(ctx context.Context, issue Issue) (Repo, error)
	// Comments returns issue and unresolved review comments, oldest first.
	Comments(ctx context.Context, issue Issue) ([]Comment, error)
	Comment(ctx context.Context, issue Issue, body string) error
	// MoveCard mirrors the lane on the board, if the board has a matching one.
	MoveCard(ctx context.Context, issue Issue, lane string) error
	// FindChange returns nil if the branch has no open change.
	FindChange(ctx context.Context, issue Issue, branch string) (*Change, error)
	// EnsureChange finds or creates the draft change that closes the issue.
	EnsureChange(ctx context.Context, issue Issue, branch string) (Change, error)
	CI(ctx context.Context, issue Issue, sha string) (CI, error)
}
