package loop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/tracker"
)

const (
	maxComment = 60_000   // GitHub refuses more than 65536 characters
	zeroWidth  = "\u200b" // a zero-width space, which defuses what it splits
)

var (
	quickAction = regexp.MustCompile(`(?m)^([ \t]*)/`)
	mention     = regexp.MustCompile(`(^|[^\w@/])@(\w)`) // not in an address or a link
	// Fenced blocks and code spans, which notify nobody.
	code = regexp.MustCompile("(?ms)^[ \t]*```.*?^[ \t]*```[ \t]*$|`[^`\n]+`")
)

// unescape removes what post added, so that it does not end up in the code.
var unescape = strings.NewReplacer("@"+zeroWidth, "@", zeroWidth+"/", "/")

// defuseMentions keeps a name such as @types/node from notifying anybody. Code
// is left as it is, so that it can still be copied.
func defuseMentions(body string) string {
	escape := func(text string) string {
		return mention.ReplaceAllString(text, "${1}@"+zeroWidth+"${2}")
	}
	var b strings.Builder
	end := 0
	for _, span := range code.FindAllStringIndex(body, -1) {
		b.WriteString(escape(body[end:span[0]]))
		b.WriteString(body[span[0]:span[1]])
		end = span[1]
	}
	return b.String() + escape(body[end:])
}

// post comments on the issue, ending with the marker.
func (j *job) post(ctx context.Context, state State, sha string, round int, body string) error {
	if home, err := os.UserHomeDir(); err == nil && home != "/" {
		body = strings.ReplaceAll(body, home, "~")
		body = strings.ReplaceAll(body, filepath.ToSlash(home), "~") // as git writes it on Windows
	}
	if len(body) > maxComment {
		body = strings.ToValidUTF8(body[:maxComment], "") + "\n\n…"
	}
	// GitLab runs lines starting with a slash as commands, on the author's
	// behalf. It drops carriage returns before looking.
	body = strings.ReplaceAll(body, "\r", "")
	body = quickAction.ReplaceAllString(body, "${1}"+zeroWidth+"/")
	body = defuseMentions(body)
	marker := Marker{State: state, SHA: sha, Round: round, Seen: j.seen}
	body += "\n\n" + marker.String()
	column := ""
	if state != ChangesRequested {
		column = tracker.InReview
	}
	limited, cancel := tracker.Within(ctx, timeout(j.config))
	defer cancel()
	if err := j.tracker.Comment(limited, j.issue, body, column); err != nil {
		j.unposted = body
		return fmt.Errorf("comment: %w", err)
	}
	j.loop.remember(j.issue.ID(), marker)
	j.loop.log("%s: %s", j.issue.ID(), state)
	return nil
}

// recording bounds writing down how a failed or aborted run ended.
const recording = 5 * time.Minute

// finish records how a run ended if it did not end with a verdict. It reports
// false if a comment is still to be written, which is then in unposted.
func (j *job) finish(ctx context.Context, err error) bool {
	if err == nil {
		return true
	}
	cause := context.Cause(ctx)
	// An ineligible issue is no longer jjjunior's, and a stopped server resumes.
	if errors.Is(cause, errIneligible) || errors.Is(cause, errShutdown) {
		return true
	}
	j.loop.logError("%s: %v", j.issue.ID(), err)
	// An abort replaces the verdict, which would otherwise start the next run.
	if j.unposted != "" && !errors.Is(cause, errAbort) {
		return false // a verdict that only needs writing
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recording)
	defer cancel()
	message := "⚠️ The run failed:\n\n```\n" + err.Error() + "\n```\n\n_Comment to retry._"
	if errors.Is(cause, errAbort) {
		message = "⏹️ The run was aborted.\n\n_Comment to resume._"
		// What was said during the run is part of why it was aborted, so it
		// must not start the next one.
		if details, err := j.look(ctx, ""); err == nil {
			j.seen = Infer(Facts{Comments: details.Comments}).Seen
		}
	}
	if postErr := j.post(ctx, NeedsHuman, "", j.decision.Round, message); postErr != nil {
		j.loop.logError("%s: %v", j.issue.ID(), postErr)
		return false
	}
	return true
}
