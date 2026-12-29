package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
)

// scripted answers every call the same way and keeps the last request.
type scripted struct {
	harness.Harness
	answer string
	err    error
	req    harness.Request
}

func (s *scripted) Run(_ context.Context, req harness.Request, events chan<- harness.Event) (harness.Result, error) {
	s.req = req
	events <- harness.Event{Kind: "text", Text: "looking"}
	return harness.Result(s.answer), s.err
}

func agent(t *testing.T, answer string) (Agent, *scripted) {
	s := &scripted{answer: answer}
	return Agent{Harness: s, Dir: filepath.Join(t.TempDir(), "tracker")}, s
}

var (
	ctx   = context.Background()
	head  = strings.Repeat("a", 40)
	issue = Issue{Repo: "g/p", Number: 4, Title: "T", URL: "https://host/g/p/-/issues/4"}
)

const change = `"change":{"number":7,"url":"https://x/7","head":"HEAD","sourceRepo":"g/p"}`

func changed(answer string) string {
	return strings.ReplaceAll(strings.ReplaceAll(answer, "CHANGE", change), "HEAD", head)
}

func TestPoll(t *testing.T) {
	a, s := agent(t, changed(`{"user":"me","issues":[{"repo":"g/p","number":4,"title":"T","url":"u","assignees":["me"],"labels":["jj"],
		CHANGE,"comments":[{"own":true,"createdAt":"2026-01-02T03:04:05.678Z","body":"b"}]}],
		"watched":[{"repo":"g/p","number":1,"closed":true}],"error":""}`))
	got, err := a.Poll(ctx, Query{Label: "jj", Scope: "g", Watch: []Issue{{Repo: "g/p", Number: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	found := got.Issues[0]
	if got.User != "me" || !found.Issue.Eligible("ME", "jj") || found.Change.Head != head ||
		found.Comments[0].CreatedAt.Nanosecond() != 678e6 || !got.Watched[0].Closed {
		t.Fatalf("%+v", got)
	}
	if s.req.Role != harness.Tracker || !strings.Contains(s.req.Prompt, "g/p#1") || !strings.Contains(s.req.Prompt, "signed-in user and has") {
		t.Fatal(s.req.Prompt)
	}

	for answer, want := range map[string]string{
		`{"error":"no access"}`:                 "no access",
		`nope`:                                  "not valid",
		`{}`:                                    "who is signed in",
		`{"user":"me","issues":[{"number":4}]}`: "invalid issue",
		`{"user":"me","issues":[{"repo":"g/p","number":4,"change":{"number":1,"head":"-x","sourceRepo":"g/p"}}]}`: "invalid change",
	} {
		a, _ := agent(t, answer)
		if _, err := a.Poll(ctx, Query{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(want, err)
		}
	}
	a, s = agent(t, `{}`)
	if _, err := a.Poll(ctx, Query{Assignee: "you"}); err != nil || !strings.Contains(s.req.Prompt, `user "you"`) {
		t.Fatal(err, s.req.Prompt)
	}
}

func TestLook(t *testing.T) {
	answer := changed(`{"title":"T","body":"D","cloneUrls":["git@host:g/p.git","https://host/g/p.git"],"defaultBranch":"main",CHANGE,"mergedHead":"HEAD",
		"comments":[{"body":"second","createdAt":"2026-01-02T00:00:00Z"},{"body":"first","createdAt":"2026-01-01T00:00:00Z"}]}`)
	a, s := agent(t, answer)
	got, err := a.Look(ctx, issue, InProgress)
	if err != nil || got.Body != "D" || got.Repo.DefaultBranch != "main" ||
		len(got.Repo.CloneURLs) != 2 || got.Repo.CloneURLs[0] != "git@host:g/p.git" ||
		got.MergedHead != head || got.Comments[0].Body != "first" {
		t.Fatalf("%+v %v", got, err)
	}
	if !strings.Contains(s.req.Prompt, InProgress) {
		t.Fatal(s.req.Prompt)
	}

	for old, bad := range map[string]string{
		"git@host:g/p.git": "git@host:other/repo.git",
		`["git@host:g/p.git","https://host/g/p.git"]`: `[]`,
		`"main"`:         `"--upload-pack=x"`,
		`"mergedHead":"`: `"mergedHead":"-`,
		`"number":7`:     `"number":0`,
		`"title"`:        `"error":"cut off","title"`,
	} {
		a, _ := agent(t, strings.Replace(answer, old, bad, 1))
		if _, err := a.Look(ctx, issue, ""); err == nil {
			t.Error(bad, "accepted")
		}
	}
}

func TestCloneURLs(t *testing.T) {
	for url, want := range map[string]bool{
		"git@host:g/p.git": true, "ssh://git@host:22/G/P": true, "https://host/g/p.git": true,
		"ext::sh -c x /g/p": false, "file:///g/p": false, "/g/p": false, "git@host:g/pp.git": false,
	} {
		if clonedFrom(url, issue) != want {
			t.Error(url)
		}
	}
	for url, want := range map[string]bool{
		"ssh://git@ssh.host:443/g/p.git": true, "git@evil.example:g/p.git": false, "https://evil.example/g/p": false,
		"https://host.evil.example/g/p": false, "https://host@evil.example/g/p": false, "https://evilhost/g/p": false,
		"git@-oproxycommand=x:g/p": false, "https://host/other/g/p": false, "git@host:other/g/p": false,
		"https://host/g/p?x=1": false,
	} {
		if clonedFrom(url, issue) != want {
			t.Error(url)
		}
	}
	below := Issue{Repo: "g/p", URL: "https://host/gitlab/g/p/-/issues/4"}
	if !clonedFrom("https://host/gitlab/g/p.git", below) || !clonedFrom("git@host:g/p.git", below) || clonedFrom("https://host/x/g/p", below) {
		t.Error("a service below a path")
	}
	if clonedFrom("git@host:g/p.git", Issue{Repo: "g/p"}) {
		t.Error("an issue without a URL")
	}
}

func TestForksAndSpelling(t *testing.T) {
	answer := changed(`{"user":"me","issues":[{"repo":"G/P","number":4,CHANGE}],"watched":[{"repo":"G/p","number":4}]}`)
	a, _ := agent(t, answer)
	got, err := a.Poll(ctx, Query{})
	if err != nil || got.Issues[0].ID() != "g/p#4" || got.Watched[0].ID() != "g/p#4" || got.Issues[0].Change == nil {
		t.Fatalf("%+v %v", got, err)
	}
	fork := func(s string) string { return strings.Replace(s, `"sourceRepo":"g/p"`, `"sourceRepo":"stranger/p"`, 1) }
	a, _ = agent(t, fork(answer))
	if got, err := a.Poll(ctx, Query{}); err != nil || got.Issues[0].Change != nil {
		t.Fatal("a fork's change in the poll", err)
	}
	a, _ = agent(t, fork(changed(`{"cloneUrls":["git@host:g/p.git"],"defaultBranch":"main",CHANGE}`)))
	if got, err := a.Look(ctx, issue, ""); err != nil || got.Change != nil {
		t.Fatal("a fork's change in the issue", err)
	}
	a, _ = agent(t, fork(changed(`{CHANGE}`)))
	if _, err := a.Open(ctx, issue, "issue-4", "main"); err == nil {
		t.Fatal("opened a fork's change")
	}
}

func TestOpenCIAndComment(t *testing.T) {
	a, s := agent(t, changed(`{CHANGE}`))
	if got, err := a.Open(ctx, issue, "issue-4", "main"); err != nil || got.Head != head || !strings.Contains(s.req.Prompt, "Closes #4") {
		t.Fatal(got, err)
	}
	for _, answer := range []string{`{}`, `{"error":"x"}`} {
		a, _ := agent(t, answer)
		if _, err := a.Open(ctx, issue, "b", "main"); err == nil {
			t.Error(answer, "accepted")
		}
	}

	a, s = agent(t, `{"state":"failed","logs":"boom"}`)
	if got, err := a.CI(ctx, "g/p", Change{Number: 7, Head: head}); err != nil || got != (CI{CIFailed, "boom"}) || !strings.Contains(s.req.Prompt, head) {
		t.Fatal(got, err)
	}
	for _, answer := range []string{`{"state":"green"}`, `{"error":"x"}`} {
		a, _ := agent(t, answer)
		if _, err := a.CI(ctx, "g/p", Change{}); err == nil {
			t.Error(answer, "accepted")
		}
	}

	a, s = agent(t, `{"error":""}`)
	if err := a.Comment(ctx, issue, "hello <!-- m -->", InReview); err != nil ||
		!strings.Contains(s.req.Prompt, "hello <!-- m -->") || !strings.Contains(s.req.Prompt, InReview) {
		t.Fatal(err, s.req.Prompt)
	}
	s.err = errors.New("crashed")
	if err := a.Comment(ctx, issue, "x", ""); err == nil {
		t.Fatal("accepted")
	}
	a.Dir = "/dev/null/no"
	if err := a.Comment(ctx, issue, "x", ""); err == nil {
		t.Fatal("ran without a directory")
	}
}

func TestSchemas(t *testing.T) {
	for _, schema := range []string{pollSchema, lookSchema, openSchema, ciSchema, doneSchema} {
		if !json.Valid([]byte(schema)) {
			t.Error(schema)
		}
	}
	limited, cancel := Within(ctx, time.Nanosecond)
	defer cancel()
	<-limited.Done()
	if !strings.Contains(context.Cause(limited).Error(), "did not answer") {
		t.Fatal(context.Cause(limited))
	}
}
