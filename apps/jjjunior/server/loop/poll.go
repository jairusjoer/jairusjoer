package loop

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/config"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/tracker"
)

func (l *Loop) poll(ctx context.Context) {
	c := l.Config()
	if len(config.Missing(c)) > 0 {
		// Runs carry on while the settings are edited, so they stay listed.
		l.publish(slices.DeleteFunc(l.Issues(), func(i protocol.Issue) bool { return !i.Running }))
		l.fail(nil)
		return
	}
	h := l.Harnesses[c.Harness]
	if h == nil || h.Available() != nil {
		return // Status says why
	}
	t := l.Tracker(h)

	// Taken before asking: a run that ends during the call is not in the answer
	// yet, and must not be started again from it.
	l.mu.Lock()
	busy := maps.Clone(l.running)
	l.mu.Unlock()

	refs, err := l.Git.Worktrees()
	if err != nil {
		l.logError("list worktrees: %v", err)
	}
	q := tracker.Query{Assignee: c.Assignee, Label: c.TriggerLabel, Scope: c.Scope}
	watched := map[string]bool{}
	watch := func(issue tracker.Issue) {
		if !watched[issue.ID()] {
			watched[issue.ID()] = true
			q.Watch = append(q.Watch, tracker.Issue{Repo: issue.Repo, Number: issue.Number})
		}
	}
	for _, ref := range refs {
		watch(tracker.Issue{Repo: ref.Repo, Number: ref.Number})
	}
	for _, j := range busy {
		watch(j.issue)
	}

	l.log("checking for issues")
	limited, cancel := tracker.Within(ctx, timeout(c))
	defer cancel()
	snapshot, err := t.Poll(limited, q)
	if err != nil {
		l.fail(fmt.Errorf("check for issues: %w", err))
		return
	}
	assignee := c.Assignee
	if assignee == "" {
		assignee = snapshot.User
	}

	previous := map[string]protocol.Issue{}
	for _, issue := range l.Issues() {
		previous[issue.ID] = issue
	}
	var issues []protocol.Issue
	var problem error
	eligible := map[string]bool{}
	for _, found := range snapshot.Issues {
		issue, id := found.Issue, found.Issue.ID()
		// The agent answered, so what it was asked for is checked again.
		if !issue.Eligible(assignee, c.TriggerLabel) || !inScope(issue.Repo, c.Scope) {
			l.log("%s: skipped, not open, in %s, assigned to %s and labelled %s (assignees %q, labels %q)",
				id, c.Scope, assignee, c.TriggerLabel, issue.Assignees, issue.Labels)
			continue
		}
		eligible[id] = true
		if _, running := busy[id]; running {
			entry, known := previous[id]
			if !known {
				entry = protocol.Issue{ID: id, Title: issue.Title, URL: issue.URL}
			}
			issues = append(issues, entry)
			continue
		}
		decision := Infer(Facts{Change: found.Change, Comments: found.Comments})
		entry := protocol.Issue{ID: id, Title: issue.Title, URL: issue.URL, Lane: string(decision.Lane), Round: decision.Round}
		if found.Change != nil {
			entry.ChangeURL = found.Change.URL
		}
		issues = append(issues, entry)
		if previous[id].Lane != entry.Lane {
			l.log("%s: %s", id, decision.phrase())
		}
		if l.retryComment(ctx, c, t, found, decision) || decision.Action == Wait {
			continue
		}
		// Acting on an answer that lacks what was just written would repeat
		// the run over and over.
		if l.forgotten(id, decision.Seen, found.Comments) {
			problem = fmt.Errorf("%s: the agent did not report jjjunior's last comment, so the issue is left alone", id)
			continue
		}
		l.start(ctx, c, t, h, issue, found.Change, decision)
	}
	l.publish(issues)
	l.abortIneligible(c, assignee, busy, eligible, snapshot.Watched)
	l.cleanUp(ctx, refs, snapshot.Watched)
	l.fail(problem)
}

// timeout is the configured limit of one agent call, validated when saved.
func timeout(c protocol.Config) time.Duration {
	d, _ := time.ParseDuration(c.Timeout)
	return d
}

func (l *Loop) publish(issues []protocol.Issue) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.issues = issues
}

func (l *Loop) remember(id string, marker Marker) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.posted[id] = marker
}

// written reports whether one of the comments is jjjunior's with that marker.
func written(comments []tracker.Comment, marker string) bool {
	return slices.ContainsFunc(comments, func(c tracker.Comment) bool {
		m, ok := parseMarker(c.Body)
		return ok && c.Own && m.String() == marker
	})
}

// forgotten reports whether the comments lack the one last written, with nothing
// said since: something new releases the issue, as the comment may be deleted.
func (l *Loop) forgotten(id string, seen time.Time, comments []tracker.Comment) bool {
	l.mu.Lock()
	marker, ok := l.posted[id]
	l.mu.Unlock()
	return ok && !written(comments, marker.String()) && !seen.Truncate(time.Millisecond).After(marker.Seen)
}

// start runs an issue in the background if there is a free slot.
func (l *Loop) start(ctx context.Context, c protocol.Config, t tracker.Tracker, h harness.Harness, issue tracker.Issue,
	change *tracker.Change, decision Decision) {
	id := issue.ID()

	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.running) >= c.Parallel {
		return
	}
	// Cancelled only with a reason, so that a run knows why it is ending.
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	j := &job{loop: l, config: c, tracker: t, harness: h, issue: issue, change: change, decision: decision, seen: decision.Seen, cancel: cancel}
	l.running[id] = j
	l.runs.Go(func() {
		defer cancel(nil)
		recorded := j.finish(ctx, j.run(ctx))
		l.mu.Lock()
		delete(l.running, id)
		if !recorded {
			l.failed[id] = unrecorded{j.seen, j.unposted}
		}
		l.mu.Unlock()
		l.Wake()
	})
}

// retryComment writes a comment that failed earlier, and reports whether the
// issue has to wait for that.
func (l *Loop) retryComment(ctx context.Context, c protocol.Config, t tracker.Tracker, found tracker.Found, decision Decision) bool {
	id := found.Issue.ID()
	l.mu.Lock()
	pending, ok := l.failed[id]
	l.mu.Unlock()
	if !ok {
		return false
	}
	marker, _ := parseMarker(pending.comment) // jjjunior wrote it
	// Something new was said, or the comment arrived after all: a call can fail
	// after the service has saved it.
	replaced := decision.Seen.After(pending.seen)
	outdated := replaced || decision.Action == Wait || written(found.Comments, marker.String())
	if !outdated {
		column := ""
		if marker.State != ChangesRequested {
			column = tracker.InReview
		}
		limited, cancel := tracker.Within(ctx, timeout(c))
		defer cancel()
		if err := t.Comment(limited, found.Issue, pending.comment, column); err != nil {
			l.logError("%s: comment: %v", id, err)
			return true
		}
		l.remember(id, marker)
	}
	l.mu.Lock()
	delete(l.failed, id)
	l.mu.Unlock()
	return !outdated
}

// abortIneligible stops the runs of issues that dropped out of the list.
func (l *Loop) abortIneligible(c protocol.Config, assignee string, busy map[string]*job, eligible map[string]bool, watched []tracker.Issue) {
	for id, j := range busy {
		if eligible[id] {
			continue
		}
		// Lists can be incomplete, so only what was said about the issue itself
		// counts.
		i := slices.IndexFunc(watched, func(w tracker.Issue) bool { return w.ID() == id })
		if i < 0 || watched[i].Eligible(assignee, c.TriggerLabel) && inScope(j.issue.Repo, c.Scope) {
			continue
		}
		l.log("%s: aborting, %v", id, errIneligible)
		j.cancel(errIneligible)
	}
}

func inScope(repo, scope string) bool {
	repo, scope = strings.ToLower(repo), strings.ToLower(scope)
	return repo == scope || strings.HasPrefix(repo, scope+"/")
}

// cleanUp removes the worktrees of closed issues.
func (l *Loop) cleanUp(ctx context.Context, refs []git.Ref, watched []tracker.Issue) {
	for _, ref := range refs {
		id := tracker.Issue{Repo: ref.Repo, Number: ref.Number}.ID()
		closed := slices.ContainsFunc(watched, func(i tracker.Issue) bool { return strings.EqualFold(i.ID(), id) && i.Closed })
		if !closed || l.isRunning(id) {
			continue
		}
		if err := l.Git.Remove(ctx, ref); err != nil {
			l.logError("%s: remove worktree: %v", id, err)
			continue
		}
		l.log("%s: closed, worktree removed", id)
	}
}
