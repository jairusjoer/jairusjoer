// Package provider is the boundary to the services that host issues and code.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/proc"
)

// Issue is an issue on a provider.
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

// Comment is an issue comment or an unresolved review comment. Providers leave
// out system notes, bots and people without write access to the repository:
// anything returned here can steer an agent.
type Comment struct {
	Author    string
	Own       bool // written by the CLI's user, which jjjunior posts as
	Body      string
	Where     string // e.g. "src/a.go:12"; empty for issue comments
	CreatedAt time.Time
}

// Change is a merge request or pull request.
type Change struct {
	Number int
	URL    string
	Head   string // commit SHA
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

// The states of CI.
const (
	CINone    CIState = "none"
	CIRunning CIState = "running"
	CIPassed  CIState = "passed"
	CIFailed  CIState = "failed"
	CIBlocked CIState = "blocked" // CI waits for a person; Logs says why
)

// The board columns mirrored onto, for providers that have them.
const (
	InProgress = "In progress"
	InReview   = "In review"
)

// Provider is implemented once per service.
type Provider interface {
	// User is who the CLI is logged in as.
	User(ctx context.Context) (string, error)
	// Issues lists the open issues in scope with the assignee and label.
	Issues(ctx context.Context, scope, assignee, label string) ([]Issue, error)
	Issue(ctx context.Context, repo string, number int) (Issue, error)
	Repo(ctx context.Context, repo string) (Repo, error)
	// Comments returns issue comments and, with a change, its unresolved
	// review comments, oldest first.
	Comments(ctx context.Context, issue Issue, change *Change) ([]Comment, error)
	Comment(ctx context.Context, issue Issue, body string) error
	// MoveCard mirrors progress on the board, if it has a matching column.
	MoveCard(ctx context.Context, issue Issue, column string) error
	// FindChange returns nil if the branch has no open change.
	FindChange(ctx context.Context, repo, branch string) (*Change, error)
	// MergedHead is the head commit of the branch's latest change merged into
	// base, or empty if there is none.
	MergedHead(ctx context.Context, repo, branch, base string) (string, error)
	// EnsureChange finds or creates the draft change that closes the issue.
	EnsureChange(ctx context.Context, issue Issue, branch, base string) (Change, error)
	// CI reports on the change's head commit.
	CI(ctx context.Context, repo string, change Change) (CI, error)
}

// All lists the defined providers.
func All() map[string]Provider {
	return map[string]Provider{"gitlab": NewGitLab(), "github": NewGitHub()}
}

// accessTTL is how long write access is remembered, so that revoking it takes
// effect without a restart.
const accessTTL = 5 * time.Minute

// accessCache remembers who may write. Only access is cached: not having it can
// change at any moment.
type accessCache struct {
	mu    sync.Mutex
	until map[string]time.Time // "repo\x00person" → when to ask again
}

func (c *accessCache) mayWrite(repo, person string, ask func() (bool, error)) (bool, error) {
	key := repo + "\x00" + person
	c.mu.Lock()
	until := c.until[key]
	c.mu.Unlock()
	if time.Now().Before(until) {
		return true, nil
	}
	may, err := ask()
	if err != nil || !may {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until == nil {
		c.until = map[string]time.Time{}
	}
	c.until[key] = time.Now().Add(accessTTL)
	return true, nil
}

// api runs a CLI's `api` command; body, if not nil, is sent as JSON.
type api func(ctx context.Context, body any, args ...string) ([]byte, error)

func cli(name string) api {
	return func(ctx context.Context, body any, args ...string) ([]byte, error) {
		var stdin []byte
		if body != nil {
			var err error
			if stdin, err = json.Marshal(body); err != nil {
				return nil, err
			}
			args = append(args, "--input", "-", "-H", "Content-Type: application/json")
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return proc.Run(ctx, proc.Cmd{Stdin: string(stdin)}, name, append([]string{"api"}, args...)...)
	}
}

func (a api) get(ctx context.Context, path string, into any) error {
	data, err := a(ctx, nil, path)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	return nil
}

func (a api) send(ctx context.Context, method, path string, body, into any) error {
	data, err := a(ctx, body, "--method", method, path)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(data, into)
}

// pages fetches every page of path. The CLIs print one JSON document per page
// or one for all of them, so each document found is handed to add.
func pages[T any](ctx context.Context, a api, path string, add func(T)) error {
	data, err := a(ctx, nil, "--paginate", path)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var page T
		if err := decoder.Decode(&page); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("GET %s: %w", path, err)
		}
		add(page)
	}
}

// list fetches every page of an endpoint returning an array.
func list[T any](ctx context.Context, a api, path string) ([]T, error) {
	var all []T
	err := pages(ctx, a, path, func(page []T) { all = append(all, page...) })
	return all, err
}

// graphql runs a query with string and integer variables.
func (a api) graphql(ctx context.Context, into any, query string, variables ...string) error {
	args := []string{"graphql", "-f", "query=" + query}
	for _, v := range variables {
		flag := "-f"
		if name, value, _ := strings.Cut(v, "="); name == "number" {
			flag, v = "-F", name+"="+value
		}
		args = append(args, flag, v)
	}
	data, err := a(ctx, nil, args...)
	if err != nil {
		return fmt.Errorf("graphql: %w", err)
	}
	var response struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return fmt.Errorf("graphql: %w", err)
	}
	if len(response.Errors) > 0 {
		return fmt.Errorf("graphql: %s", response.Errors[0].Message)
	}
	return json.Unmarshal(response.Data, into)
}

func byCreation(comments []Comment) []Comment {
	slices.SortStableFunc(comments, func(a, b Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return comments
}

var (
	ansi      = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	section   = regexp.MustCompile(`section_(start|end):\d+:[^\r\n]*\r?`)
	timestamp = regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT[\d:.]+Z ([0-9a-f]{2}[OE]\+? ?)?`)
)

// logTail is the end of a job log without terminal noise.
func logTail(name, url, log string) string {
	log = timestamp.ReplaceAllString(section.ReplaceAllString(ansi.ReplaceAllString(log, ""), ""), "")
	lines := strings.Split(strings.TrimSpace(log), "\n")
	text := strings.Join(lines[max(0, len(lines)-150):], "\n")
	if len(text) > 20_000 {
		text = strings.ToValidUTF8(text[len(text)-20_000:], "")
	}
	return fmt.Sprintf("### Job %q %s\n\n```\n%s\n```\n\n", name, url, text)
}
