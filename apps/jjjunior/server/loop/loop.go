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
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/tracker"
)

// Why a run's context was cancelled.
var (
	errAbort      = errors.New("aborted by a client")
	errIneligible = errors.New("the issue is no longer eligible")
	errShutdown   = errors.New("the server is stopping")
)

// Git keeps clones and worktrees apart by this name.
const space = "tracker"

// Loop checks for issues and runs agents on them. Everything it knows is in
// memory and rebuilt from the issues.
type Loop struct {
	Config    func() protocol.Config
	Tracker   func(harness.Harness) tracker.Tracker
	Harnesses map[string]harness.Harness
	Git       *git.Git
	Emit      func(protocol.Event)

	Interval   time.Duration // between polls, each of which is an agent call
	CIInterval time.Duration // before asking again about unfinished CI

	wake chan struct{}
	runs sync.WaitGroup

	mu      sync.Mutex
	running map[string]*job
	failed  map[string]unrecorded // runs whose comment could not be written
	posted  map[string]string     // the marker last written per issue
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
func New(cfg func() protocol.Config, t func(harness.Harness) tracker.Tracker, harnesses map[string]harness.Harness,
	g *git.Git, emit func(protocol.Event)) *Loop {
	return &Loop{
		Config: cfg, Tracker: t, Harnesses: harnesses, Git: g, Emit: emit,
		Interval: 15 * time.Minute, CIInterval: 20 * time.Second,
		wake: make(chan struct{}, 1), running: map[string]*job{}, failed: map[string]unrecorded{}, posted: map[string]string{},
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

	refs, err := l.Git.Worktrees(space)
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
		decision := Infer(Facts{Closed: issue.Closed, Change: found.Change, Comments: found.Comments})
		entry := protocol.Issue{ID: id, Title: issue.Title, URL: issue.URL, Lane: string(decision.Lane), Round: decision.Round}
		if found.Change != nil {
			entry.ChangeURL = found.Change.URL
		}
		issues = append(issues, entry)
		if previous[id].Lane != entry.Lane {
			l.log("%s → %s (%s)", id, decision.Lane, decision.Action)
		}
		if l.retryComment(ctx, c, t, found, decision) || decision.Action == Wait {
			continue
		}
		// Acting on an answer that lacks what was just written would repeat
		// the run over and over.
		if l.forgotten(id, found.Comments) {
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
	l.posted[id] = marker.String()
}

// written reports whether one of the comments is jjjunior's with that marker.
func written(comments []tracker.Comment, marker string) bool {
	return slices.ContainsFunc(comments, func(c tracker.Comment) bool {
		m, ok := parseMarker(c.Body)
		return ok && c.Own && m.String() == marker
	})
}

// forgotten reports whether the comments lack the one last written.
func (l *Loop) forgotten(id string, comments []tracker.Comment) bool {
	l.mu.Lock()
	marker, ok := l.posted[id]
	l.mu.Unlock()
	return ok && !written(comments, marker)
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
		closed := slices.ContainsFunc(watched, func(i tracker.Issue) bool { return i.ID() == id && i.Closed })
		if _, running := l.job(id); running || !closed {
			continue
		}
		if err := l.Git.Remove(ctx, space, ref); err != nil {
			l.logError("%s: remove worktree: %v", id, err)
			continue
		}
		l.log("%s: closed, worktree removed", id)
	}
}
