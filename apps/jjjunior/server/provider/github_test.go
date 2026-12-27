package provider

import (
	"context"
	"strings"
	"testing"
)

func github(t *testing.T, calls *[]string, routes ...route) *GitHub {
	g := NewGitHub()
	g.api = stub(t, calls, append(routes, route{"user", `{"login":"me"}`})...)
	return g
}

const githubIssueJSON = `{"number":4,"title":"T","body":"D","state":"open","html_url":"u","repository_url":"https://api.github.com/repos/o/r","labels":[{"name":"jjjunior"}],"assignees":[{"login":"me"}]}`

func TestGitHubIssues(t *testing.T) {
	ctx := context.Background()
	pr := `{"number":5,"pull_request":{}}`
	g := github(t, nil,
		route{"repos/o/r/issues?", "[" + githubIssueJSON + "," + pr + "]"},
		route{"search/issues", `{"items":[` + githubIssueJSON + `]}{"items":[]}`},
		route{"repos/o/r/issues/4", githubIssueJSON},
		route{"repos/o/r", `{"ssh_url":"ssh","default_branch":"main"}`})
	for _, scope := range []string{"o/r", "o"} {
		issues, err := g.Issues(ctx, scope, "me", "jjjunior")
		if err != nil || len(issues) != 1 || issues[0].Repo != "o/r" || !issues[0].Eligible("me", "jjjunior") {
			t.Fatal(scope, issues, err)
		}
	}
	if i, err := g.Issue(ctx, "o/r", 4); err != nil || i.Title != "T" {
		t.Fatal(i, err)
	}
	if r, err := g.Repo(ctx, "o/r"); err != nil || r.CloneURL != "ssh" {
		t.Fatal(r, err)
	}
	if _, err := github(t, nil, route{"search", "error:x"}).Issues(ctx, "o", "me", "l"); err == nil {
		t.Fatal("no error")
	}
	if _, err := github(t, nil, route{"user", "error:x"}).User(ctx); err == nil {
		t.Fatal("no error")
	}
}

func TestGitHubComments(t *testing.T) {
	ctx := context.Background()
	comment := func(login, kind, association, body, extra string) string {
		return `{"body":"` + body + `","author_association":"` + association + `","user":{"login":"` + login + `","type":"` + kind + `"}` + extra + `}`
	}
	at := func(day string) string { return `,"created_at":"2026-01-0` + day + `T00:00:00Z"` }
	thread := func(resolved, body, association, kind, line string) string {
		return `{"isResolved":` + resolved + `,"comments":{"nodes":[{"body":"` + body + `","path":"a.go",` + line + `,"publishedAt":"2026-01-05T00:00:00Z","authorAssociation":"` + association + `","author":{"login":"dev","__typename":"` + kind + `"}}]}}`
	}
	page := func(next, nodes string) string {
		return `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":` + next + `,"endCursor":"c1"},"nodes":[` + nodes + `]}}}}}`
	}
	routes := []route{
		{"issues/4/comments", "[" + comment("me", "User", "NONE", "mine", at("2")) + "," + comment("x", "User", "NONE", "inject", at("2")) + "," + comment("ci", "Bot", "MEMBER", "beep", at("2")) + "]"},
		{"issues/7/comments", "[" + comment("dev", "User", "OWNER", "conversation", at("1")) + "]"},
		{"pulls/7/reviews", "[" + comment("dev", "User", "COLLABORATOR", "summary", `,"state":"CHANGES_REQUESTED","submitted_at":"2026-01-04T00:00:00Z"`) + "," +
			comment("dev", "User", "OWNER", "draft", `,"state":"PENDING"`) + "," + comment("dev", "User", "OWNER", "", `,"state":"APPROVED"`) + "]"},
		{"endCursor=c1", page("false", thread("false", "second", "MEMBER", "User", `"originalLine":9`))},
		{"graphql", page("true", thread("false", "first", "MEMBER", "User", `"line":3`)+","+thread("true", "resolved", "OWNER", "User", `"line":1`)+","+thread("false", "beep", "OWNER", "Bot", `"line":1`))},
	}
	got, err := github(t, nil, routes...).Comments(ctx, Issue{Repo: "o/r", Number: 4}, &Change{Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, c := range got {
		bodies = append(bodies, c.Body+c.Where)
	}
	if strings.Join(bodies, ",") != "conversation,mine,summary,firsta.go:3,seconda.go:9" || !got[1].Own || got[0].Own {
		t.Fatal(bodies)
	}
	if got, err := github(t, nil, routes...).Comments(ctx, Issue{Repo: "o/r", Number: 4}, nil); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	for _, broken := range []string{"user", "reviews", "graphql"} {
		if _, err := github(t, nil, append([]route{{broken, "error:x"}}, routes...)...).Comments(ctx, Issue{Repo: "o/r", Number: 4}, &Change{Number: 7}); err == nil {
			t.Error(broken)
		}
	}
}

func TestGitHubWrites(t *testing.T) {
	ctx := context.Background()
	issue := Issue{Repo: "o/r", Number: 4, Title: "T"}
	created := `{"number":7,"html_url":"u","head":{"sha":"abc","repo":{"full_name":"o/r"}}}`
	items := `{"data":{"repository":{"issue":{"projectItems":{"nodes":[{"id":"i","project":{"id":"p","field":{"id":"f","options":[{"id":"o1","name":"Todo"},{"id":"o2","name":"In Progress"}]}}}]}}}}}`
	var calls []string
	g := github(t, &calls,
		route{"issues/4/comments", "{}"},
		route{"projectItems", items},
		route{"updateProjectV2", `{"data":{}}`},
		route{"pulls?", "[]"},
		route{`"draft":true`, "error:Draft pull requests are not supported"},
		route{"repos/o/r/pulls", created},
		route{"assignees", "{}"})
	if err := g.Comment(ctx, issue, "hi"); err != nil {
		t.Fatal(err)
	}
	if err := g.MoveCard(ctx, issue, InProgress); err != nil || !strings.Contains(calls[len(calls)-1], "option=o2") {
		t.Fatal(calls, err)
	}
	c, err := g.EnsureChange(ctx, issue, "issue-4", "main")
	if err != nil || c != (Change{7, "u", "abc"}) || !strings.Contains(strings.Join(calls, "\n"), "Closes #4") {
		t.Fatal(c, err, calls)
	}
	existing := github(t, nil, route{"pulls?", "[" + created + "]"})
	if c, err := existing.EnsureChange(ctx, issue, "issue-4", "main"); err != nil || c.Number != 7 {
		t.Fatal(c, err)
	}
	for _, broken := range [][]route{
		{{"pulls", "error:x"}},
		{{"pulls?", "[]"}, {"user", "error:x"}},
		{{"pulls?", "[]"}, {"pulls", "error:x"}},
	} {
		if _, err := github(t, nil, broken...).EnsureChange(ctx, issue, "b", "main"); err == nil {
			t.Error(broken)
		}
	}
	for _, broken := range [][]route{{{"projectItems", "error:x"}}, {{"projectItems", items}, {"update", "error:x"}}} {
		if err := github(t, nil, broken...).MoveCard(ctx, issue, InProgress); err == nil {
			t.Error(broken)
		}
	}
}

func TestGitHubCI(t *testing.T) {
	ctx := context.Background()
	ci := func(checks, statuses, runs string, extra ...route) (CI, error) {
		return github(t, nil, append(extra,
			route{"check-runs", `{"check_runs":[` + checks + `]}`},
			route{"/status", `{"statuses":[` + statuses + `]}`},
			route{"actions/runs", `{"workflow_runs":[` + runs + `]}`})...).CI(ctx, "o/r", Change{Head: "abc"})
	}
	ok := `{"status":"completed","conclusion":"success"}`
	for name, test := range map[string]struct {
		checks, statuses, runs string
		want                   CIState
	}{
		"none":            {"", "", "", CINone},
		"queued workflow": {ok, "", `{"status":"queued"}`, CIRunning},
		"running check":   {`{"status":"in_progress"}`, "", "", CIRunning},
		"pending status":  {ok, `{"state":"pending"}`, "", CIRunning},
		"passed":          {ok, `{"state":"success"}`, `{"status":"completed"}`, CIPassed},
		"broken workflow": {"", "", `{"status":"completed","conclusion":"startup_failure"}`, CIFailed},
		"needs approval":  {"", "", `{"status":"completed","conclusion":"action_required"}`, CIBlocked},
		"failed status":   {ok, `{"state":"failure","context":"deploy"}`, "", CIFailed},
	} {
		got, err := ci(test.checks, test.statuses, test.runs)
		if err != nil || got.State != test.want {
			t.Error(name, got, err)
		}
	}

	failed := `{"id":1,"name":"test","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}},
		{"id":2,"name":"scan","status":"completed","conclusion":"cancelled","output":{"summary":"found it"}}`
	got, err := ci(failed, "", "", route{"jobs/1/logs", "boom in test"})
	if err != nil || got.State != CIFailed || !strings.Contains(got.Logs, "boom in test") || !strings.Contains(got.Logs, "found it") {
		t.Fatal(got, err)
	}
	if got, _ := ci(failed, "", "", route{"jobs/1/logs", "error:expired"}); !strings.Contains(got.Logs, "failure") {
		t.Fatal(got)
	}
	for _, broken := range []string{"check-runs", "/status", "actions/runs"} {
		if _, err := ci(ok, "", "", route{broken, "error:x"}); err == nil {
			t.Error(broken)
		}
	}
}

func TestGitHubMergedHead(t *testing.T) {
	ctx := context.Background()
	pulls := `[{"head":{"sha":"closed","repo":{"full_name":"o/r"}}},{"merged_at":"x","head":{"sha":"abc","repo":{"full_name":"o/r"}}}]`
	for reply, want := range map[string]string{pulls: "abc", "[]": ""} {
		if got, err := github(t, nil, route{"state=closed", reply}).MergedHead(ctx, "o/r", "b", "main"); err != nil || got != want {
			t.Error(got, err)
		}
	}
	if _, err := github(t, nil, route{"state=closed", "error:x"}).MergedHead(ctx, "o/r", "b", "main"); err == nil {
		t.Error("no error")
	}
}

func TestGitHubIgnoresForks(t *testing.T) {
	g := github(t, nil, route{"pulls?", `[{"number":9,"head":{"repo":{"full_name":"x/r"}}}]`})
	if c, err := g.FindChange(context.Background(), "o/r", "issue-4"); err != nil || c != nil {
		t.Fatal(c, err)
	}
}
