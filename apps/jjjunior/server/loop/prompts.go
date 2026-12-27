package loop

import (
	_ "embed" // the system prompts
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/provider"
)

var (
	//go:embed prompts/implementer.md
	implementerPrompt string
	//go:embed prompts/reviewer.md
	reviewerPrompt string
)

var implementationSchema = json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["done","blocked"]},"summary":{"type":"string","description":"What was changed and how it was verified"},"question":{"type":"string","description":"Only when blocked: what the human must clarify"}},"required":["status","summary"],"additionalProperties":false}`)

var reviewSchema = json.RawMessage(`{"type":"object","properties":{"approved":{"type":"boolean"},"findings":{"type":"string","description":"Markdown list of blocking issues; empty when approved"},"verification":{"type":"string","description":"Exact commands you ran yourself and their results"}},"required":["approved","findings","verification"],"additionalProperties":false}`)

type implementation struct {
	Status   string
	Summary  string
	Question string
}

func (i *implementation) valid() error {
	if i.Status != "done" && i.Status != "blocked" {
		return fmt.Errorf("status is %q", i.Status)
	}
	return nil
}

type review struct {
	Approved     *bool
	Findings     string
	Verification string
}

func (r *review) valid() error {
	if r.Approved == nil {
		return errors.New("approved is missing")
	}
	return nil
}

// unescape removes what post added, so that it does not end up in the code.
var unescape = strings.NewReplacer("@\u200b", "@", "\u200b/", "/")

// task describes the issue and its discussion.
func task(issue provider.Issue, repo provider.Repo, comments []provider.Comment) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Repository %s, default branch %s, working branch %s.\n\n# Issue #%d: %s\n\n%s\n",
		issue.Repo, repo.DefaultBranch, git.Branch(issue.Number), issue.Number, issue.Title, issue.Body)
	if len(comments) > 0 {
		b.WriteString("\n## Comments, oldest first\n")
	}
	for _, c := range comments {
		author := c.Author
		if _, ok := parseMarker(c.Body); ok && c.Own {
			author = "jjjunior"
		}
		if c.Where != "" {
			author += " on " + c.Where
		}
		fmt.Fprintf(&b, "\n**%s**:\n%s\n", author, unescape.Replace(stripMarker(c.Body)))
	}
	return b.String()
}

func implementPrompt(issue provider.Issue, repo provider.Repo, comments []provider.Comment, fix string) string {
	prompt := task(issue, repo, comments)
	if fix != "" {
		prompt += "\n## To fix now\n\n" + fix + "\n"
	}
	return prompt
}

func reviewPrompt(issue provider.Issue, repo provider.Repo, comments []provider.Comment, summary string) string {
	if summary == "" {
		summary = "(none)"
	}
	return task(issue, repo, comments) + fmt.Sprintf(
		"\n## Review\n\nThe changes are `git diff origin/%s...HEAD`.\n\nThe implementer's summary, which you must not trust:\n\n%s\n",
		repo.DefaultBranch, summary)
}
