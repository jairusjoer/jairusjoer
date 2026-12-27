package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GitLab talks to GitLab through glab, which holds the token and the host.
type GitLab struct {
	api api

	mu     sync.Mutex
	userID int
	user   string
	access accessCache
}

// NewGitLab returns the GitLab provider.
func NewGitLab() *GitLab { return &GitLab{api: cli("glab")} }

func project(repo string) string { return "projects/" + url.PathEscape(repo) }

// User implements Provider.
func (g *GitLab) User(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.user == "" {
		var me struct {
			ID       int
			Username string
		}
		if err := g.api.get(ctx, "user", &me); err != nil {
			return "", err
		}
		g.userID, g.user = me.ID, me.Username
	}
	return g.user, nil
}

type gitlabIssue struct {
	IID         int
	Title       string
	Description string
	WebURL      string `json:"web_url"`
	State       string
	Labels      []string
	Assignees   []struct{ Username string }
	References  struct{ Full string }
}

func (i gitlabIssue) issue() Issue {
	repo, _, _ := strings.Cut(i.References.Full, "#")
	issue := Issue{Repo: repo, Number: i.IID, Title: i.Title, Body: i.Description, URL: i.WebURL, Closed: i.State == "closed", Labels: i.Labels}
	for _, a := range i.Assignees {
		issue.Assignees = append(issue.Assignees, a.Username)
	}
	return issue
}

// Issues implements Provider. scope is a group.
func (g *GitLab) Issues(ctx context.Context, scope, assignee, label string) ([]Issue, error) {
	query := url.Values{"assignee_username": {assignee}, "labels": {label}, "state": {"opened"}, "per_page": {"100"}}
	found, err := list[gitlabIssue](ctx, g.api, "groups/"+url.PathEscape(scope)+"/issues?"+query.Encode())
	if err != nil {
		return nil, err
	}
	issues := []Issue{}
	for _, i := range found {
		issues = append(issues, i.issue())
	}
	return issues, nil
}

// Issue implements Provider.
func (g *GitLab) Issue(ctx context.Context, repo string, number int) (Issue, error) {
	var i gitlabIssue
	err := g.api.get(ctx, fmt.Sprintf("%s/issues/%d", project(repo), number), &i)
	issue := i.issue()
	issue.Repo = repo
	return issue, err
}

// Repo implements Provider.
func (g *GitLab) Repo(ctx context.Context, repo string) (Repo, error) {
	var p struct {
		SSH    string `json:"ssh_url_to_repo"`
		Branch string `json:"default_branch"`
	}
	err := g.api.get(ctx, project(repo), &p)
	return Repo{CloneURL: p.SSH, DefaultBranch: p.Branch}, err
}

type gitlabNote struct {
	Body   string
	System bool
	Author struct {
		ID       int
		Username string
	}
	CreatedAt  time.Time `json:"created_at"`
	Resolvable bool
	Resolved   bool
	Position   *struct {
		NewPath string `json:"new_path"`
		NewLine int    `json:"new_line"`
		OldPath string `json:"old_path"`
		OldLine int    `json:"old_line"`
	}
}

// Comments implements Provider.
func (g *GitLab) Comments(ctx context.Context, issue Issue, change *Change) ([]Comment, error) {
	if _, err := g.User(ctx); err != nil {
		return nil, err
	}
	notes, err := list[gitlabNote](ctx, g.api, fmt.Sprintf("%s/issues/%d/notes?sort=asc&per_page=100", project(issue.Repo), issue.Number))
	if err != nil {
		return nil, err
	}
	if change != nil {
		discussions, err := list[struct{ Notes []gitlabNote }](ctx, g.api,
			fmt.Sprintf("%s/merge_requests/%d/discussions?per_page=100", project(issue.Repo), change.Number))
		if err != nil {
			return nil, err
		}
		for _, d := range discussions {
			notes = append(notes, d.Notes...)
		}
	}

	var comments []Comment
	for _, n := range notes {
		if n.System || (n.Resolvable && n.Resolved) {
			continue
		}
		c := Comment{Author: n.Author.Username, Own: n.Author.ID == g.userID, Body: n.Body, CreatedAt: n.CreatedAt}
		if p := n.Position; p != nil {
			c.Where = fmt.Sprintf("%s:%d", p.NewPath, p.NewLine)
			if p.NewLine == 0 {
				c.Where = fmt.Sprintf("%s:%d (removed)", p.OldPath, p.OldLine)
			}
		}
		if !c.Own {
			trusted, err := g.mayWrite(ctx, issue.Repo, n.Author.ID, n.Author.Username)
			if err != nil {
				return nil, err
			}
			if !trusted {
				continue
			}
		}
		comments = append(comments, c)
	}
	return byCreation(comments), nil
}

var gitlabBot = regexp.MustCompile(`^(project|group)_\d+_bot`)

// mayWrite reports whether a person, not a bot, is at least a developer of the
// project. Only some bots can be told by their name; service accounts cannot.
func (g *GitLab) mayWrite(ctx context.Context, repo string, id int, username string) (bool, error) {
	if gitlabBot.MatchString(username) {
		return false, nil
	}
	return g.access.mayWrite(repo, strconv.Itoa(id), func() (bool, error) {
		var member struct {
			AccessLevel int `json:"access_level"`
		}
		err := g.api.get(ctx, fmt.Sprintf("%s/members/all/%d", project(repo), id), &member)
		if err != nil && !strings.Contains(err.Error(), "HTTP 404") {
			return false, err
		}
		if member.AccessLevel < 30 {
			return false, nil
		}
		var user struct{ Bot bool }
		err = g.api.get(ctx, fmt.Sprintf("users/%d", id), &user)
		return !user.Bot, err
	})
}

// GitLab refuses longer titles.
const maxTitle = 255

// changeTitle names the change after the issue, shortened to fit.
func changeTitle(issue string) string {
	const prefix, suffix = `Draft: Resolve "`, `"`
	if runes, room := []rune(issue), maxTitle-len(prefix)-len(suffix); len(runes) > room {
		issue = string(runes[:room-1]) + "…"
	}
	return prefix + issue + suffix
}

// Comment implements Provider.
func (g *GitLab) Comment(ctx context.Context, issue Issue, body string) error {
	path := fmt.Sprintf("%s/issues/%d/notes", project(issue.Repo), issue.Number)
	return g.api.send(ctx, "POST", path, map[string]string{"body": body}, nil)
}

// MoveCard implements Provider with work item statuses.
func (g *GitLab) MoveCard(ctx context.Context, issue Issue, column string) error {
	var found struct {
		Project struct {
			WorkItems struct{ Nodes []struct{ ID string } }
		}
	}
	err := g.api.graphql(ctx, &found, `query($path:ID!,$iid:String!){project(fullPath:$path){workItems(iid:$iid){nodes{id}}}}`,
		"path="+issue.Repo, fmt.Sprintf("iid=%d", issue.Number))
	if err != nil || len(found.Project.WorkItems.Nodes) == 0 {
		return err
	}
	// Status names are matched exactly, and GitLab's own use sentence case
	// while boards often title-case custom ones.
	names := []string{column}
	if column == InReview {
		names = append(names, "In Review")
	}
	for _, name := range names {
		var moved struct{ WorkItemUpdate struct{ Errors []string } }
		err = g.api.graphql(ctx, &moved, `mutation($id:WorkItemID!,$name:String!){workItemUpdate(input:{id:$id,statusWidget:{name:$name}}){errors}}`,
			"id="+found.Project.WorkItems.Nodes[0].ID, "name="+name)
		if err == nil && len(moved.WorkItemUpdate.Errors) > 0 {
			err = fmt.Errorf("set status: %s", strings.Join(moved.WorkItemUpdate.Errors, "; "))
		}
		if err == nil {
			return nil
		}
	}
	return err
}

// FindChange implements Provider.
func (g *GitLab) FindChange(ctx context.Context, repo, branch string) (*Change, error) {
	var found []gitlabChange
	query := url.Values{"state": {"opened"}, "source_branch": {branch}, "per_page": {"100"}}
	if err := g.api.get(ctx, project(repo)+"/merge_requests?"+query.Encode(), &found); err != nil {
		return nil, err
	}
	for _, f := range found {
		// A fork can use the same branch name; that is somebody else's change.
		if f.SourceProject == f.TargetProject {
			c := f.change()
			return &c, nil
		}
	}
	return nil, nil
}

// MergedHead implements Provider.
func (g *GitLab) MergedHead(ctx context.Context, repo, branch, base string) (string, error) {
	var found []gitlabChange
	query := url.Values{"state": {"merged"}, "source_branch": {branch}, "target_branch": {base}, "order_by": {"updated_at"}, "per_page": {"100"}}
	if err := g.api.get(ctx, project(repo)+"/merge_requests?"+query.Encode(), &found); err != nil {
		return "", err
	}
	for _, f := range found {
		if f.SourceProject == f.TargetProject {
			return f.SHA, nil
		}
	}
	return "", nil
}

type gitlabChange struct {
	IID           int
	SHA           string
	WebURL        string `json:"web_url"`
	SourceProject int    `json:"source_project_id"`
	TargetProject int    `json:"target_project_id"`
}

func (c gitlabChange) change() Change { return Change{Number: c.IID, URL: c.WebURL, Head: c.SHA} }

// EnsureChange implements Provider.
func (g *GitLab) EnsureChange(ctx context.Context, issue Issue, branch, base string) (Change, error) {
	if c, err := g.FindChange(ctx, issue.Repo, branch); err != nil || c != nil {
		if c == nil {
			return Change{}, err
		}
		return *c, nil
	}
	if _, err := g.User(ctx); err != nil {
		return Change{}, err
	}
	var created gitlabChange
	err := g.api.send(ctx, "POST", project(issue.Repo)+"/merge_requests", map[string]any{
		"source_branch":        branch,
		"target_branch":        base,
		"title":                changeTitle(issue.Title),
		"description":          fmt.Sprintf("Closes #%d", issue.Number),
		"assignee_ids":         []int{g.userID},
		"remove_source_branch": true,
	}, &created)
	return created.change(), err
}

var gitlabPending = []string{"created", "waiting_for_resource", "waiting_for_callback", "preparing", "pending", "running", "scheduled", "canceling"}

type gitlabPipeline struct {
	ID     int
	SHA    string
	Ref    string
	Status string
	Source string
	WebURL string `json:"web_url"`
}

// pipelines lists what ran for the change's head commit. That includes merge
// request pipelines on a temporary merge of it, which have their own commit.
func (g *GitLab) pipelines(ctx context.Context, repo string, change Change) ([]gitlabPipeline, error) {
	found, err := list[gitlabPipeline](ctx, g.api, project(repo)+"/pipelines?per_page=100&sha="+url.QueryEscape(change.Head))
	if err != nil {
		return nil, err
	}
	var merged []gitlabPipeline
	err = g.api.get(ctx, fmt.Sprintf("%s/merge_requests/%d/pipelines?per_page=20", project(repo), change.Number), &merged)
	if err != nil {
		return nil, err
	}
	for _, p := range merged {
		if slices.ContainsFunc(found, func(f gitlabPipeline) bool { return f.ID == p.ID }) {
			continue
		}
		if p.SHA != change.Head {
			var commit struct {
				Parents []string `json:"parent_ids"`
			}
			if err := g.api.get(ctx, project(repo)+"/repository/commits/"+url.PathEscape(p.SHA), &commit); err != nil {
				return nil, err
			}
			if !slices.Contains(commit.Parents, change.Head) {
				continue
			}
		}
		found = append(found, p)
	}
	// Schedules and Duo workflows say nothing about the change.
	return latest(slices.DeleteFunc(found, func(p gitlabPipeline) bool {
		return p.Source == "schedule" || p.Source == "duo_workflow"
	})), nil
}

// latest keeps the newest pipeline of each ref and source, since running one
// again replaces the result. A push can be run again by hand or over the API;
// any other source says something different. A skipped pipeline replaces
// nothing.
func latest(pipelines []gitlabPipeline) []gitlabPipeline {
	slices.SortFunc(pipelines, func(a, b gitlabPipeline) int { return b.ID - a.ID })
	seen := map[string]bool{}
	return slices.DeleteFunc(pipelines, func(p gitlabPipeline) bool {
		if p.Status == "skipped" {
			return false
		}
		source := p.Source
		if source == "web" || source == "api" {
			source = "push"
		}
		key := p.Ref + "\x00" + source
		old := seen[key]
		seen[key] = true
		return old
	})
}

// CI implements Provider.
func (g *GitLab) CI(ctx context.Context, repo string, change Change) (CI, error) {
	pipelines, err := g.pipelines(ctx, repo, change)
	if err != nil {
		return CI{}, err
	}
	if len(pipelines) == 0 {
		return CI{State: CINone}, nil
	}
	var failed []gitlabPipeline
	passed, manual, skipped, canceled := false, false, false, false
	for _, p := range pipelines {
		switch {
		case slices.Contains(gitlabPending, p.Status):
			return CI{State: CIRunning}, nil
		case p.Status == "failed":
			failed = append(failed, p)
		case p.Status == "manual": // a manual job that later stages wait for
			manual = true
		case p.Status == "success":
			passed = true
		case p.Status == "skipped":
			skipped = true
		case p.Status == "canceled": // and not run again since
			canceled = true
		}
	}
	if len(failed) == 0 {
		switch {
		case manual:
			return CI{State: CIBlocked, Logs: "A pipeline waits for a manual job."}, nil
		case canceled: // what it would have checked is unknown
			return CI{State: CIBlocked, Logs: "A pipeline was canceled; run it again."}, nil
		case passed:
			return CI{State: CIPassed}, nil
		case skipped: // as with [skip ci] in a commit message
			return CI{State: CIBlocked, Logs: "Every pipeline was skipped, so nothing was checked."}, nil
		}
		return CI{State: CIBlocked, Logs: "No pipeline succeeded."}, nil
	}

	var logs strings.Builder
	for _, p := range failed {
		before := logs.Len()
		if err := g.failures(ctx, project(repo), p.ID, 0, &logs); err != nil {
			return CI{}, err
		}
		if logs.Len() == before {
			fmt.Fprintf(&logs, "### Pipeline %s\n\nFailed without a job log.\n\n", p.WebURL)
		}
	}
	return CI{State: CIFailed, Logs: logs.String()}, nil
}

// maxTriggers is how deep pipelines triggered by pipelines are followed.
const maxTriggers = 3

// failures writes the logs of a pipeline's failed jobs, and of those in the
// pipelines it triggered.
func (g *GitLab) failures(ctx context.Context, project string, pipeline, depth int, logs *strings.Builder) error {
	var jobs []struct {
		ID      int
		Name    string
		WebURL  string `json:"web_url"`
		Allowed bool   `json:"allow_failure"`
	}
	if err := g.api.get(ctx, fmt.Sprintf("%s/pipelines/%d/jobs?scope[]=failed&per_page=20", project, pipeline), &jobs); err != nil {
		return err
	}
	for _, job := range jobs {
		if job.Allowed {
			continue
		}
		trace, err := g.api(ctx, nil, fmt.Sprintf("%s/jobs/%d/trace", project, job.ID))
		if err != nil {
			trace = []byte("log unavailable: " + err.Error())
		}
		// glab prints a trace as it is, unless it happens to be JSON.
		var text string
		if json.Unmarshal(trace, &text) != nil {
			text = string(trace)
		}
		logs.WriteString(logTail(job.Name, job.WebURL, text))
	}

	var triggers []struct {
		Name       string
		WebURL     string `json:"web_url"`
		Allowed    bool   `json:"allow_failure"`
		Downstream *struct {
			ID     int
			WebURL string `json:"web_url"`
		} `json:"downstream_pipeline"`
	}
	if err := g.api.get(ctx, fmt.Sprintf("%s/pipelines/%d/bridges?scope[]=failed&per_page=20", project, pipeline), &triggers); err != nil {
		return err
	}
	for _, t := range triggers {
		if t.Allowed {
			continue
		}
		before := logs.Len()
		if d := t.Downstream; d != nil && depth < maxTriggers {
			// It can be in another project, which only its address names.
			address, err := url.Parse(d.WebURL)
			if err == nil {
				path, _, _ := strings.Cut(strings.TrimPrefix(address.Path, "/"), "/-/pipelines/")
				err = g.failures(ctx, "projects/"+url.PathEscape(path), d.ID, depth+1, logs)
			}
			if err != nil {
				fmt.Fprintf(logs, "### Pipeline %s\n\nLog unavailable: %s\n\n", d.WebURL, err)
			}
		}
		if logs.Len() == before {
			fmt.Fprintf(logs, "### Job %q %s\n\nThe pipeline it triggers failed.\n\n", t.Name, t.WebURL)
		}
	}
	return nil
}
