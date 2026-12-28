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

func (l *Loop) isRunning(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.running[id]
	return ok
}
