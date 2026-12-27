package provider

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// GitHub talks to GitHub through gh, which holds the token and the host.
type GitHub struct {
	api api

	mu   sync.Mutex
	user string
}

// NewGitHub returns the GitHub provider.
func NewGitHub() *GitHub { return &GitHub{api: cli("gh")} }

// User implements Provider.
func (g *GitHub) User(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.user == "" {
		var me struct{ Login string }
		if err := g.api.get(ctx, "user", &me); err != nil {
			return "", err
		}
		g.user = me.Login
	}
	return g.user, nil
}

type githubIssue struct {
	Number        int
	Title         string
	Body          string
	State         string
	HTMLURL       string    `json:"html_url"`
	RepositoryURL string    `json:"repository_url"`
	PullRequest   *struct{} `json:"pull_request"`
	Labels        []struct{ Name string }
	Assignees     []struct{ Login string }
}

func (i githubIssue) issue() Issue {
	_, repo, _ := strings.Cut(i.RepositoryURL, "/repos/")
	issue := Issue{Repo: repo, Number: i.Number, Title: i.Title, Body: i.Body, URL: i.HTMLURL, Closed: i.State == "closed"}
	for _, l := range i.Labels {
		issue.Labels = append(issue.Labels, l.Name)
	}
	for _, a := range i.Assignees {
		issue.Assignees = append(issue.Assignees, a.Login)
	}
	return issue
}

// Issues implements Provider. scope is an owner or owner/repo.
func (g *GitHub) Issues(ctx context.Context, scope, assignee, label string) ([]Issue, error) {
	var found []githubIssue
	var err error
	if strings.Contains(scope, "/") {
		query := url.Values{"assignee": {assignee}, "labels": {label}, "state": {"open"}, "per_page": {"100"}}
		found, err = list[githubIssue](ctx, g.api, "repos/"+scope+"/issues?"+query.Encode())
	} else {
		q := fmt.Sprintf("is:issue is:open assignee:%s label:\"%s\" user:%s", assignee, label, scope)
		query := url.Values{"q": {q}, "per_page": {"100"}}
		err = pages(ctx, g.api, "search/issues?"+query.Encode(), func(page struct{ Items []githubIssue }) {
			found = append(found, page.Items...)
		})
	}
	if err != nil {
		return nil, err
	}
	issues := []Issue{}
	for _, i := range found {
		if i.PullRequest == nil {
			issues = append(issues, i.issue())
		}
	}
	return issues, nil
}

// Issue implements Provider.
func (g *GitHub) Issue(ctx context.Context, repo string, number int) (Issue, error) {
	var i githubIssue
	err := g.api.get(ctx, fmt.Sprintf("repos/%s/issues/%d", repo, number), &i)
	issue := i.issue()
	issue.Repo = repo
	return issue, err
}

// Repo implements Provider.
func (g *GitHub) Repo(ctx context.Context, repo string) (Repo, error) {
	var r struct {
		SSH    string `json:"ssh_url"`
		Branch string `json:"default_branch"`
	}
	err := g.api.get(ctx, "repos/"+repo, &r)
	return Repo{CloneURL: r.SSH, DefaultBranch: r.Branch}, err
}

type githubComment struct {
	Body        string
	State       string    // reviews only
	CreatedAt   time.Time `json:"created_at"`
	SubmittedAt time.Time `json:"submitted_at"` // reviews only
	Association string    `json:"author_association"`
	User        struct {
		Login string
		Type  string
	}
}

// trusted reports whether an author_association means write access.
func trusted(association string) bool {
	return slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, association)
}

const threadsQuery = `query($owner:String!,$name:String!,$number:Int!,$endCursor:String){repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(first:100,after:$endCursor){pageInfo{hasNextPage endCursor} nodes{isResolved comments(last:50){nodes{body path line originalLine publishedAt authorAssociation author{login __typename}}}}}}}}`

type githubThreads struct {
	Repository struct {
		PullRequest struct {
			ReviewThreads struct {
				PageInfo struct {
					HasNextPage bool
					EndCursor   string
				}
				Nodes []struct {
					IsResolved bool
					Comments   struct {
						Nodes []struct {
							Body, Path         string
							Line, OriginalLine int
							PublishedAt        time.Time
							AuthorAssociation  string
							Author             struct {
								Login    string
								Typename string `json:"__typename"`
							}
						}
					}
				}
			}
		}
	}
}

// Comments implements Provider: the issue's comments and, with a change, its
// conversation, review summaries and unresolved threads.
func (g *GitHub) Comments(ctx context.Context, issue Issue, change *Change) ([]Comment, error) {
	me, err := g.User(ctx)
	if err != nil {
		return nil, err
	}
	var comments []Comment
	add := func(c Comment, association, userType string) {
		c.Own = strings.EqualFold(c.Author, me)
		if c.Own || (userType != "Bot" && trusted(association)) {
			comments = append(comments, c)
		}
	}
	paths := []string{fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", issue.Repo, issue.Number)}
	if change != nil {
		paths = append(paths,
			fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", issue.Repo, change.Number),
			fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", issue.Repo, change.Number))
	}
	for _, path := range paths {
		found, err := list[githubComment](ctx, g.api, path)
		if err != nil {
			return nil, err
		}
		for _, c := range found {
			if c.Body == "" || c.State == "PENDING" || c.State == "DISMISSED" {
				continue
			}
			created := c.CreatedAt
			if !c.SubmittedAt.IsZero() {
				created = c.SubmittedAt
			}
			add(Comment{Author: c.User.Login, Body: c.Body, CreatedAt: created}, c.Association, c.User.Type)
		}
	}
	if change == nil {
		return byCreation(comments), nil
	}

	owner, name, _ := strings.Cut(issue.Repo, "/")
	for cursor := ""; ; {
		var data githubThreads
		variables := []string{"owner=" + owner, "name=" + name, fmt.Sprintf("number=%d", change.Number)}
		if cursor != "" {
			variables = append(variables, "endCursor="+cursor)
		}
		if err := g.api.graphql(ctx, &data, threadsQuery, variables...); err != nil {
			return nil, err
		}
		threads := data.Repository.PullRequest.ReviewThreads
		for _, thread := range threads.Nodes {
			if thread.IsResolved {
				continue
			}
			for _, c := range thread.Comments.Nodes {
				line := c.Line
				if line == 0 {
					line = c.OriginalLine
				}
				add(Comment{Author: c.Author.Login, Body: c.Body, Where: fmt.Sprintf("%s:%d", c.Path, line), CreatedAt: c.PublishedAt},
					c.AuthorAssociation, c.Author.Typename)
			}
		}
		if !threads.PageInfo.HasNextPage {
			return byCreation(comments), nil
		}
		cursor = threads.PageInfo.EndCursor
	}
}

// Comment implements Provider.
func (g *GitHub) Comment(ctx context.Context, issue Issue, body string) error {
	path := fmt.Sprintf("repos/%s/issues/%d/comments", issue.Repo, issue.Number)
	return g.api.send(ctx, "POST", path, map[string]string{"body": body}, nil)
}

const cardQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){issue(number:$number){projectItems(first:20){nodes{id project{id field(name:"Status"){... on ProjectV2SingleSelectField{id options{id name}}}}}}}}}`

const moveMutation = `mutation($project:ID!,$item:ID!,$field:ID!,$option:String!){updateProjectV2ItemFieldValue(input:{projectId:$project,itemId:$item,fieldId:$field,value:{singleSelectOptionId:$option}}){clientMutationId}}`

// MoveCard implements Provider with the Status field of the issue's projects.
// It needs the CLI to have the project scope.
func (g *GitHub) MoveCard(ctx context.Context, issue Issue, column string) error {
	var data struct {
		Repository struct {
			Issue struct {
				ProjectItems struct {
					Nodes []struct {
						ID      string
						Project struct {
							ID    string
							Field struct {
								ID      string
								Options []struct{ ID, Name string }
							}
						}
					}
				}
			}
		}
	}
	owner, name, _ := strings.Cut(issue.Repo, "/")
	if err := g.api.graphql(ctx, &data, cardQuery, "owner="+owner, "name="+name, fmt.Sprintf("number=%d", issue.Number)); err != nil {
		return err
	}
	for _, item := range data.Repository.Issue.ProjectItems.Nodes {
		for _, option := range item.Project.Field.Options {
			if !strings.EqualFold(option.Name, column) {
				continue
			}
			var ignored struct{}
			if err := g.api.graphql(ctx, &ignored, moveMutation, "project="+item.Project.ID, "item="+item.ID,
				"field="+item.Project.Field.ID, "option="+option.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// MergedHead implements Provider.
func (g *GitHub) MergedHead(ctx context.Context, repo, branch, base string) (string, error) {
	owner, _, _ := strings.Cut(repo, "/")
	query := url.Values{"state": {"closed"}, "head": {owner + ":" + branch}, "base": {base}, "sort": {"updated"}, "direction": {"desc"}, "per_page": {"100"}}
	var found []githubChange
	if err := g.api.get(ctx, "repos/"+repo+"/pulls?"+query.Encode(), &found); err != nil {
		return "", err
	}
	for _, f := range found {
		if f.MergedAt != "" && strings.EqualFold(f.Head.Repo.FullName, repo) {
			return f.Head.SHA, nil
		}
	}
	return "", nil
}

type githubChange struct {
	Number   int
	MergedAt string `json:"merged_at"`
	HTMLURL  string `json:"html_url"`
	Head     struct {
		SHA  string
		Repo struct {
			FullName string `json:"full_name"`
		}
	}
}

func (c githubChange) change() Change {
	return Change{Number: c.Number, URL: c.HTMLURL, Head: c.Head.SHA}
}

// FindChange implements Provider.
func (g *GitHub) FindChange(ctx context.Context, repo, branch string) (*Change, error) {
	owner, _, _ := strings.Cut(repo, "/")
	query := url.Values{"state": {"open"}, "head": {owner + ":" + branch}}
	var found []githubChange
	if err := g.api.get(ctx, "repos/"+repo+"/pulls?"+query.Encode(), &found); err != nil {
		return nil, err
	}
	for _, f := range found {
		// A fork can use the same branch name; that is somebody else's change.
		if strings.EqualFold(f.Head.Repo.FullName, repo) {
			c := f.change()
			return &c, nil
		}
	}
	return nil, nil
}

// EnsureChange implements Provider.
func (g *GitHub) EnsureChange(ctx context.Context, issue Issue, branch, base string) (Change, error) {
	if c, err := g.FindChange(ctx, issue.Repo, branch); err != nil || c != nil {
		if c == nil {
			return Change{}, err
		}
		return *c, nil
	}
	me, err := g.User(ctx)
	if err != nil {
		return Change{}, err
	}
	body := map[string]any{"title": issue.Title, "head": branch, "base": base, "body": fmt.Sprintf("Closes #%d", issue.Number), "draft": true}
	var created githubChange
	err = g.api.send(ctx, "POST", "repos/"+issue.Repo+"/pulls", body, &created)
	// Private repositories on some plans have no drafts.
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "draft pull requests are not supported") {
		body["draft"] = false
		err = g.api.send(ctx, "POST", "repos/"+issue.Repo+"/pulls", body, &created)
	}
	if err != nil {
		return Change{}, err
	}
	// Assigning is a convenience; the change exists either way.
	_ = g.api.send(ctx, "POST", fmt.Sprintf("repos/%s/issues/%d/assignees", issue.Repo, created.Number),
		map[string]any{"assignees": []string{me}}, nil)
	return created.change(), nil
}

type githubCheck struct {
	ID         int
	Name       string
	Status     string
	Conclusion string
	DetailsURL string `json:"details_url"`
	App        struct{ Slug string }
	Output     struct{ Title, Summary, Text string }
}

// CI implements Provider from check runs, commit statuses and, because jobs
// that depend on others appear late, workflow runs.
func (g *GitHub) CI(ctx context.Context, repo string, change Change) (CI, error) {
	base, sha := "repos/"+repo, change.Head
	var checks []githubCheck
	if err := pages(ctx, g.api, base+"/commits/"+sha+"/check-runs?per_page=100", func(page struct {
		CheckRuns []githubCheck `json:"check_runs"`
	}) {
		checks = append(checks, page.CheckRuns...)
	}); err != nil {
		return CI{}, err
	}
	var combined struct {
		Statuses []struct {
			State       string
			Context     string
			Description string
			TargetURL   string `json:"target_url"`
		}
	}
	if err := g.api.get(ctx, base+"/commits/"+sha+"/status?per_page=100", &combined); err != nil {
		return CI{}, err
	}
	var workflows struct {
		Runs []struct {
			Name       string
			Status     string
			Conclusion string
			HTMLURL    string `json:"html_url"`
		} `json:"workflow_runs"`
	}
	if err := g.api.get(ctx, base+"/actions/runs?per_page=100&head_sha="+sha, &workflows); err != nil {
		return CI{}, err
	}

	if len(checks)+len(combined.Statuses)+len(workflows.Runs) == 0 {
		return CI{State: CINone}, nil
	}
	for _, w := range workflows.Runs {
		if w.Status != "completed" {
			return CI{State: CIRunning}, nil
		}
	}
	var failed []githubCheck
	var logs strings.Builder
	for _, c := range checks {
		if c.Status != "completed" {
			return CI{State: CIRunning}, nil
		}
		if !slices.Contains([]string{"success", "neutral", "skipped"}, c.Conclusion) {
			failed = append(failed, c)
		}
	}
	for _, s := range combined.Statuses {
		switch s.State {
		case "pending":
			return CI{State: CIRunning}, nil
		case "failure", "error":
			fmt.Fprintf(&logs, "### Status %q %s\n\n%s\n\n", s.Context, s.TargetURL, s.Description)
		}
	}
	for _, c := range failed {
		text := strings.Join([]string{c.Conclusion, c.Output.Title, c.Output.Summary, c.Output.Text}, "\n")
		if c.App.Slug == "github-actions" {
			if log, err := g.api(ctx, nil, fmt.Sprintf("%s/actions/jobs/%d/logs", base, c.ID)); err == nil {
				text = string(log)
			}
		}
		logs.WriteString(logTail(c.Name, c.DetailsURL, text))
	}
	// A workflow can fail without any job, for example when its file is broken.
	blocked := ""
	for _, w := range workflows.Runs {
		switch w.Conclusion {
		case "failure", "startup_failure", "timed_out":
			if len(failed) == 0 {
				fmt.Fprintf(&logs, "### Workflow %q %s\n\nEnded with %s.\n\n", w.Name, w.HTMLURL, w.Conclusion)
			}
		case "action_required":
			blocked = fmt.Sprintf("Workflow %q waits for approval: %s", w.Name, w.HTMLURL)
		}
	}
	if logs.Len() > 0 {
		return CI{State: CIFailed, Logs: logs.String()}, nil
	}
	if blocked != "" {
		return CI{State: CIBlocked, Logs: blocked}, nil
	}
	return CI{State: CIPassed}, nil
}
