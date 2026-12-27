package loop

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/config"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/provider"
)

// Why a run's context was cancelled.
var (
	errAbort      = errors.New("aborted by a client")
	errIneligible = errors.New("the issue is no longer eligible")
	errShutdown   = errors.New("the server is stopping")
)

// Loop polls the provider and runs agents on issues. Everything it knows is in
// memory and rebuilt from the provider.
type Loop struct {
	Config    func() protocol.Config
	Providers map[string]provider.Provider
	Harnesses map[string]harness.Harness
	Git       *git.Git
	Emit      func(protocol.Event)

	Interval   time.Duration // between polls
	CIInterval time.Duration // between CI checks
	NoCI       time.Duration // without a pipeline, the repository has no CI

	wake chan struct{}
	runs sync.WaitGroup

	mu      sync.Mutex
	running map[string]*job
	failed  map[string]unrecorded // runs whose comment could not be written
	issues  []protocol.Issue
	problem string // why the last poll failed
	steps   int
}

// unrecorded is a comment to write again. Until then the issue is left alone,
// unless a human says something new.
type unrecorded struct {
	seen    time.Time // newest human comment at the time
	comment string
}

// New returns a loop with the fixed intervals.
func New(cfg func() protocol.Config, providers map[string]provider.Provider, harnesses map[string]harness.Harness,
	g *git.Git, emit func(protocol.Event)) *Loop {
	return &Loop{
		Config: cfg, Providers: providers, Harnesses: harnesses, Git: g, Emit: emit,
		Interval: time.Minute, CIInterval: 20 * time.Second, NoCI: 3 * time.Minute,
		wake: make(chan struct{}, 1), running: map[string]*job{}, failed: map[string]unrecorded{},
	}
}

// Run polls until ctx is cancelled, then aborts the runs and waits for them.
func (l *Loop) Run(ctx context.Context) {
	ticker := time.NewTicker(l.Interval)
	defer ticker.Stop()
	for {
		l.poll(ctx)
		select {
		case <-ticker.C:
		case <-l.wake:
		case <-ctx.Done():
			l.mu.Lock()
			for _, j := range l.running {
				j.cancel(errShutdown)
			}
			l.mu.Unlock()
			l.runs.Wait()
			return
		}
	}
}

// Wake polls now.
func (l *Loop) Wake() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Reset polls again after the configuration changed.
func (l *Loop) Reset() { l.Wake() }

// Abort cancels the run of an issue, if there is one.
func (l *Loop) Abort(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	j, ok := l.running[id]
	if ok {
		j.cancel(errAbort)
	}
	return ok
}

// Issues lists the eligible issues as of the last poll.
func (l *Loop) Issues() []protocol.Issue {
	l.mu.Lock()
	defer l.mu.Unlock()
	issues := append([]protocol.Issue{}, l.issues...)
	for i := range issues {
		_, issues[i].Running = l.running[issues[i].ID]
	}
	return issues
}

// Status reports what is missing and what is wrong.
func (l *Loop) Status() protocol.Status {
	c := l.Config()
	s := protocol.Status{Missing: config.Missing(c), Warnings: []string{}, Harnesses: []string{}}
	for _, name := range slices.Sorted(maps.Keys(l.Harnesses)) {
		if l.Harnesses[name].Available() == nil {
			s.Harnesses = append(s.Harnesses, name)
		}
	}
	if len(s.Missing) > 0 {
		s.Warnings = append(s.Warnings, "set "+strings.Join(s.Missing, ", ")+" to start")
	}
	if h, ok := l.Harnesses[c.Harness]; ok {
		if err := h.Available(); err != nil {
			found := strings.Join(s.Harnesses, ", ")
			if found == "" {
				found = "none"
			}
			s.Warnings = append(s.Warnings, fmt.Sprintf("%s; defined harnesses found: %s", err, found))
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.problem != "" {
		s.Warnings = append(s.Warnings, l.problem)
	}
	return s
}

func (l *Loop) log(format string, args ...any) {
	l.Emit(protocol.Event{Type: protocol.Output, Kind: "log", Text: fmt.Sprintf(format, args...)})
}

func (l *Loop) logError(format string, args ...any) {
	l.Emit(protocol.Event{Type: protocol.Output, Kind: "error", Text: fmt.Sprintf(format, args...)})
}

// fail records why polling does not work, logging each new reason once.
func (l *Loop) fail(err error) {
	problem := ""
	if err != nil {
		problem = err.Error()
	}
	l.mu.Lock()
	changed := l.problem != problem
	l.problem = problem
	l.mu.Unlock()
	if changed && err != nil {
		l.logError("%s", problem)
	}
}

func (l *Loop) job(id string) (*job, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	j, ok := l.running[id]
	return j, ok
}

func (l *Loop) poll(ctx context.Context) {
	c := l.Config()
	if len(config.Missing(c)) > 0 {
		// Runs carry on while the settings are edited, so they stay listed.
		l.publish(slices.DeleteFunc(l.Issues(), func(i protocol.Issue) bool { return !i.Running }))
		l.fail(nil)
		return
	}
	p := l.Providers[c.Provider]
	assignee := c.Assignee
	if assignee == "" {
		var err error
		if assignee, err = p.User(ctx); err != nil {
			l.fail(fmt.Errorf("who am I: %w", err))
			return
		}
	}
	found, err := p.Issues(ctx, c.Scope, assignee, c.TriggerLabel)
	if err != nil {
		l.fail(fmt.Errorf("list issues: %w", err))
		return
	}

	previous := map[string]protocol.Issue{}
	for _, issue := range l.Issues() {
		previous[issue.ID] = issue
	}
	var issues []protocol.Issue
	var problem error
	eligible := map[string]bool{}
	for _, issue := range found {
		if !issue.Eligible(assignee, c.TriggerLabel) {
			continue
		}
		eligible[issue.ID()] = true
		// Asked before the facts are fetched: a run that ends in between has
		// already written its marker by the time they are read.
		if _, running := l.job(issue.ID()); running {
			entry, known := previous[issue.ID()]
			if !known {
				entry = protocol.Issue{ID: issue.ID(), Title: issue.Title, URL: issue.URL}
			}
			issues = append(issues, entry)
			continue
		}
		change, decision, err := l.look(ctx, p, issue)
		if err != nil {
			problem = fmt.Errorf("%s: %w", issue.ID(), err)
			continue
		}
		entry := protocol.Issue{ID: issue.ID(), Title: issue.Title, URL: issue.URL, Lane: string(decision.Lane), Round: decision.Round}
		if change != nil {
			entry.ChangeURL = change.URL
		}
		issues = append(issues, entry)
		if previous[entry.ID].Lane != entry.Lane {
			l.log("%s → %s (%s)", entry.ID, decision.Lane, decision.Action)
		}
		if l.retryComment(ctx, p, issue, change, decision) {
			continue
		}
		if decision.Action != Wait {
			l.start(ctx, c, p, issue, change, decision)
		}
	}
	l.publish(issues)
	l.abortIneligible(ctx, c, p, assignee, eligible)
	l.cleanUp(ctx, c.Provider, p, eligible)
	l.fail(problem)
}

func (l *Loop) publish(issues []protocol.Issue) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.issues = issues
}

// look gathers the facts about an issue and infers its lane.
func (l *Loop) look(ctx context.Context, p provider.Provider, issue provider.Issue) (*provider.Change, Decision, error) {
	change, err := p.FindChange(ctx, issue.Repo, git.Branch(issue.Number))
	if err != nil {
		return nil, Decision{}, err
	}
	comments, err := p.Comments(ctx, issue, change)
	if err != nil {
		return nil, Decision{}, err
	}
	return change, Infer(Facts{Closed: issue.Closed, Change: change, Comments: comments}), nil
}

// start runs an issue in the background if there is a free slot and a harness.
func (l *Loop) start(ctx context.Context, c protocol.Config, p provider.Provider, issue provider.Issue,
	change *provider.Change, decision Decision) {
	h := l.Harnesses[c.Harness]
	if h == nil || h.Available() != nil {
		return
	}
	id := issue.ID()

	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.running) >= c.Parallel {
		return
	}
	// Cancelled only with a reason, so that a run knows why it is ending.
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	j := &job{loop: l, config: c, provider: p, harness: h, issue: issue, change: change, decision: decision, seen: decision.Seen, cancel: cancel}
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
func (l *Loop) retryComment(ctx context.Context, p provider.Provider, issue provider.Issue, change *provider.Change, decision Decision) bool {
	id := issue.ID()
	l.mu.Lock()
	pending, found := l.failed[id]
	l.mu.Unlock()
	if !found {
		return false
	}
	// Something new was said, or the comment arrived after all.
	replaced := decision.Seen.After(pending.seen)
	outdated := replaced || decision.Action == Wait
	if !outdated {
		// A call can fail after the provider has saved the comment.
		comments, err := p.Comments(ctx, issue, change)
		if err != nil {
			l.logError("%s: %v", id, err)
			return true
		}
		arrived := slices.ContainsFunc(comments, func(c provider.Comment) bool {
			return c.Own && strings.TrimSpace(c.Body) == strings.TrimSpace(pending.comment)
		})
		if arrived {
			outdated = true
		} else if err := p.Comment(ctx, issue, pending.comment); err != nil {
			l.logError("%s: comment: %v", id, err)
			return true
		}
	}
	// The run that could not comment did not get to move the card either.
	if marker, ok := parseMarker(pending.comment); ok && !replaced && marker.State != ChangesRequested {
		if err := p.MoveCard(ctx, issue, provider.InReview); err != nil {
			l.log("%s: card not moved to %q: %v", id, provider.InReview, err)
		}
	}
	l.mu.Lock()
	delete(l.failed, id)
	l.mu.Unlock()
	return !outdated
}

// abortIneligible stops the runs of issues that dropped out of the list.
func (l *Loop) abortIneligible(ctx context.Context, c protocol.Config, p provider.Provider, assignee string, eligible map[string]bool) {
	l.mu.Lock()
	jobs := maps.Clone(l.running)
	l.mu.Unlock()
	for id, j := range jobs {
		if eligible[id] && j.config.Provider == c.Provider {
			continue
		}
		// Lists can lag behind, so ask about the issue itself before aborting.
		if j.config.Provider == c.Provider {
			issue, err := p.Issue(ctx, j.issue.Repo, j.issue.Number)
			if err != nil || issue.Eligible(assignee, c.TriggerLabel) && inScope(issue.Repo, c.Scope) {
				continue
			}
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
func (l *Loop) cleanUp(ctx context.Context, space string, p provider.Provider, eligible map[string]bool) {
	refs, err := l.Git.Worktrees(space)
	if err != nil {
		l.logError("list worktrees: %v", err)
	}
	for _, ref := range refs {
		id := provider.Issue{Repo: ref.Repo, Number: ref.Number}.ID()
		if _, running := l.job(id); running || eligible[id] {
			continue
		}
		issue, err := p.Issue(ctx, ref.Repo, ref.Number)
		if err != nil || !issue.Closed {
			continue
		}
		if err := l.Git.Remove(ctx, space, ref); err != nil {
			l.logError("%s: remove worktree: %v", id, err)
			continue
		}
		l.log("%s: closed, worktree removed", id)
	}
}
