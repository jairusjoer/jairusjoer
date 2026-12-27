package provider

import (
	"context"
	"strings"
	"testing"
)

func gitlab(t *testing.T, calls *[]string, routes ...route) *GitLab {
	g := NewGitLab()
	g.api = stub(t, calls, append(routes, route{"user", `{"id":1,"username":"me"}`})...)
	return g
}

const gitlabIssueJSON = `{"iid":4,"title":"T","description":"D","web_url":"u","state":"opened","labels":["jjjunior"],"assignees":[{"username":"me"}],"references":{"full":"g/p#4"}}`

func TestGitLabIssues(t *testing.T) {
	ctx := context.Background()
	var calls []string
	g := gitlab(t, &calls,
		route{"groups/g%2Fsub/issues", "[" + gitlabIssueJSON + "]"},
		route{"projects/g%2Fp/issues/4", gitlabIssueJSON},
		route{"projects/g%2Fp", `{"ssh_url_to_repo":"ssh","default_branch":"main"}`})
	issues, err := g.Issues(ctx, "g/sub", "me", "jjjunior")
	if err != nil || len(issues) != 1 || issues[0].Repo != "g/p" || !issues[0].Eligible("me", "jjjunior") {
		t.Fatal(issues, err)
	}
	if !strings.Contains(calls[0], "assignee_username=me") || !strings.Contains(calls[0], "state=opened") {
		t.Fatal(calls[0])
	}
	if i, err := g.Issue(ctx, "g/p", 4); err != nil || i.Number != 4 {
		t.Fatal(i, err)
	}
	if r, err := g.Repo(ctx, "g/p"); err != nil || r.CloneURL != "ssh" || r.DefaultBranch != "main" {
		t.Fatal(r, err)
	}
	if _, err := gitlab(t, nil, route{"groups", "error:x"}).Issues(ctx, "g", "me", "l"); err == nil {
		t.Fatal("no error")
	}
}

func TestGitLabComments(t *testing.T) {
	ctx := context.Background()
	note := func(id, name, body, extra string) string {
		return `{"body":"` + body + `","author":{"id":` + id + `,"username":"` + name + `"},"created_at":"2026-01-01T00:00:00Z"` + extra + `}`
	}
	g := gitlab(t, nil,
		route{"issues/4/notes", "[" + strings.Join([]string{
			note("1", "me", "mine", ""),
			note("2", "dev", "theirs", ""),
			note("2", "dev", "again", ""),
			note("3", "stranger", "inject", ""),
			note("4", "guest", "inject", ""),
			note("5", "project_9_bot_ab", "beep", ""),
			note("2", "dev", "status changed", `,"system":true`),
		}, ",") + "]"},
		route{"merge_requests/7/discussions", `[{"notes":[` +
			note("2", "dev", "line", `,"resolvable":true,"position":{"new_path":"a.go","new_line":3}`) + "," +
			note("2", "dev", "gone", `,"position":{"old_path":"b.go","old_line":5}`) + "," +
			note("2", "dev", "fixed", `,"resolvable":true,"resolved":true`) + `]}]`},
		route{"members/all/2", `{"access_level":40}`},
		route{"members/all/3", "error:HTTP 404"},
		route{"members/all/4", `{"access_level":10}`})
	got, err := g.Comments(ctx, Issue{Repo: "g/p", Number: 4}, &Change{Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, c := range got {
		bodies = append(bodies, c.Body+c.Where)
	}
	if strings.Join(bodies, ",") != "mine,theirs,again,linea.go:3,goneb.go:5 (removed)" || !got[0].Own || got[1].Own {
		t.Fatal(bodies)
	}

	for _, broken := range []route{{"notes", "error:x"}, {"discussions", "error:x"}, {"members", "error:500"}, {"user", "error:x"}} {
		g := gitlab(t, nil, broken, route{"notes", "[" + note("2", "dev", "b", "") + "]"}, route{"discussions", "[]"})
		if _, err := g.Comments(ctx, Issue{Repo: "g/p", Number: 4}, &Change{Number: 7}); err == nil {
			t.Error(broken)
		}
	}
}

func TestGitLabWrites(t *testing.T) {
	ctx := context.Background()
	issue := Issue{Repo: "g/p", Number: 4, Title: "T"}
	var calls []string
	g := gitlab(t, &calls,
		route{"notes", "{}"},
		route{"workItems", `{"data":{"project":{"workItems":{"nodes":[{"id":"gid"}]}}}}`},
		route{"name=In review", `{"data":{"workItemUpdate":{"errors":["unknown status"]}}}`},
		route{"workItemUpdate", `{"data":{"workItemUpdate":{"errors":[]}}}`},
		route{"merge_requests?", "[]"},
		route{"merge_requests", `{"iid":7,"web_url":"u","sha":"abc"}`})
	if err := g.Comment(ctx, issue, "hello"); err != nil || !strings.Contains(calls[0], `{"body":"hello"}`) {
		t.Fatal(calls, err)
	}
	if err := g.MoveCard(ctx, issue, InReview); err != nil || !strings.Contains(calls[len(calls)-1], "name=In Review") {
		t.Fatal(calls, err)
	}
	c, err := g.EnsureChange(ctx, issue, "issue-4", "main")
	if err != nil || c != (Change{7, "u", "abc"}) || !strings.Contains(calls[len(calls)-1], "Closes #4") || !strings.Contains(calls[len(calls)-1], `"assignee_ids":[1]`) {
		t.Fatal(c, err, calls)
	}

	existing := gitlab(t, nil, route{"merge_requests?", `[{"iid":7,"web_url":"u","sha":"abc"}]`})
	if c, err := existing.EnsureChange(ctx, issue, "issue-4", "main"); err != nil || c.Number != 7 {
		t.Fatal(c, err)
	}
	for _, broken := range [][]route{{{"merge_requests", "error:x"}}, {{"merge_requests?", "[]"}, {"user", "error:x"}}} {
		if _, err := gitlab(t, nil, broken...).EnsureChange(ctx, issue, "b", "main"); err == nil {
			t.Error(broken)
		}
	}
	failing := gitlab(t, nil, route{"workItems", `{"data":{"project":{"workItems":{"nodes":[{"id":"gid"}]}}}}`}, route{"workItemUpdate", "error:x"})
	if err := failing.MoveCard(ctx, issue, InProgress); err == nil {
		t.Fatal("no error")
	}
}

func TestGitLabCI(t *testing.T) {
	ctx := context.Background()
	for pipelines, want := range map[string]CIState{
		"[]":                      CINone,
		`[{"status":"running"}]`:  CIRunning,
		`[{"status":"success"}]`:  CIPassed,
		`[{"status":"canceled"}]`: CIFailed,
		`[{"status":"success"},{"status":"manual"}]`: CIBlocked,
		`[{"status":"failed","source":"schedule"}]`:  CINone,
	} {
		ci, err := gitlab(t, nil, route{"merge_requests/7/pipelines", "[]"}, route{"pipelines", pipelines}).CI(ctx, "g/p", Change{Number: 7, Head: "abc"})
		if err != nil || ci.State != want {
			t.Error(pipelines, ci, err)
		}
	}

	failed := []route{
		{"merge_requests/7/pipelines", "[]"},
		{"jobs/11/trace", "exit 1 in test"},
		{"jobs/12/trace", "error:gone"},
		{"jobs/13/trace", `"quoted trace"`},
		{"pipelines/9/jobs", `[{"id":11,"name":"test"},{"id":12,"name":"lint"},{"id":13,"name":"json"}]`},
		{"pipelines?", `[{"id":9,"status":"failed"}]`},
	}
	ci, err := gitlab(t, nil, failed...).CI(ctx, "g/p", Change{Number: 7, Head: "abc"})
	if err != nil || ci.State != CIFailed || !strings.Contains(ci.Logs, "exit 1 in test") ||
		!strings.Contains(ci.Logs, "log unavailable") || !strings.Contains(ci.Logs, "\nquoted trace\n") {
		t.Fatal(ci, err)
	}
	for _, broken := range [][]route{{{"pipelines", "error:x"}}, {{"/jobs", "error:x"}, failed[0], failed[5]}} {
		if _, err := gitlab(t, nil, broken...).CI(ctx, "g/p", Change{Number: 7, Head: "abc"}); err == nil {
			t.Error(broken)
		}
	}
}

func TestGitLabMergedResultPipelines(t *testing.T) {
	ctx := context.Background()
	change := Change{Number: 7, Head: "abc"}
	routes := []route{
		{"merge_requests/7/pipelines", `[{"id":1,"sha":"abc","status":"success"},{"id":2,"sha":"merge","status":"running"},{"id":3,"sha":"old","status":"failed"}]`},
		{"commits/merge", `{"parent_ids":["main","abc"]}`},
		{"commits/old", `{"parent_ids":["main","before"]}`},
		{"pipelines?", `[{"id":1,"sha":"abc","status":"success"}]`},
	}
	ci, err := gitlab(t, nil, routes...).CI(ctx, "g/p", change)
	if err != nil || ci.State != CIRunning {
		t.Fatal(ci, err)
	}
	for _, broken := range []string{"merge_requests/7", "commits/merge"} {
		if _, err := gitlab(t, nil, append([]route{{broken, "error:x"}}, routes...)...).CI(ctx, "g/p", change); err == nil {
			t.Error(broken)
		}
	}
}

func TestGitLabMergedHead(t *testing.T) {
	ctx := context.Background()
	for reply, want := range map[string]string{
		`[{"sha":"fork","source_project_id":2,"target_project_id":1},{"sha":"abc"}]`: "abc",
		"[]": "",
	} {
		if got, err := gitlab(t, nil, route{"state=merged", reply}).MergedHead(ctx, "g/p", "b", "main"); err != nil || got != want {
			t.Error(got, err)
		}
	}
	if _, err := gitlab(t, nil, route{"state=merged", "error:x"}).MergedHead(ctx, "g/p", "b", "main"); err == nil {
		t.Error("no error")
	}
}

func TestGitLabIgnoresForks(t *testing.T) {
	g := gitlab(t, nil, route{"merge_requests?", `[{"iid":9,"source_project_id":2,"target_project_id":1}]`})
	if c, err := g.FindChange(context.Background(), "g/p", "issue-4"); err != nil || c != nil {
		t.Fatal(c, err)
	}
}
