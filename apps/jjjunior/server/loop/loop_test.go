package loop

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/tracker"
)

func TestApproved(t *testing.T) {
	w := newWorld(t)
	w.agent.review = func(dir string) { // a reviewer that writes anyway
		_ = os.WriteFile(filepath.Join(dir, "junk"), nil, 0o600)
		sh(dir, "add", "-A")
		sh(dir, "commit", "-m", "junk")
	}
	w.tick()
	w.expect("approved")
	if w.fake.created != 1 || !strings.Contains(w.last(), "added file1") || !strings.Contains(w.last(), "ran tests") {
		t.Fatalf("changes %d, comment %q", w.fake.created, w.last())
	}
	if log := sh(w.fake.origin, "log", "--format=%s", "issue-1"); strings.Contains(log, "junk") {
		t.Fatalf("the reviewer's commit was pushed: %s", log)
	}
	if got := strings.Join(w.fake.moves, ","); got != "In progress,In review" {
		t.Fatalf("moves %s", got)
	}

	w.tick() // waits for the human
	w.tick()
	w.expect("approved")
	issues := w.loop.Issues()
	if len(issues) != 1 || issues[0].Lane != "review" || issues[0].Round != 1 || issues[0].ChangeURL == "" {
		t.Fatalf("issues %+v", issues)
	}

	w.fake.say("please rename it")
	w.tick()
	w.expect("approved", "approved")
	if !strings.Contains(w.agent.prompts[2], "please rename it") || w.fake.created != 1 {
		t.Fatalf("prompt %q", w.agent.prompts[2])
	}

	w.fake.issues[0].Closed = true
	w.tick()
	refs, err := w.loop.Git.Worktrees()
	if err != nil || len(refs) != 0 {
		t.Fatalf("worktrees %v %v\n%s", refs, err, w.output())
	}
}

// The implementer may push and open the change itself, before jjjunior does.
func TestImplementerPublishes(t *testing.T) {
	w := newWorld(t)
	w.agent.implement = func(_ context.Context, dir string) (string, error) {
		out := w.agent.commit(dir)
		sh(dir, "push", "origin", "issue-1")
		w.fake.mu.Lock()
		defer w.fake.mu.Unlock()
		w.fake.changes["issue-1"] = true
		return out, nil
	}
	for _, states := range [][]string{{"approved"}, {"approved", "approved"}} { // then rework
		w.tick()
		w.expect(states...)
		head := sh(w.fake.origin, "rev-parse", "issue-1")
		if w.fake.created != 0 || !strings.Contains(w.last(), "https://example.com/7") || !strings.Contains(w.last(), "sha="+head) {
			t.Fatalf("changes %d, comment %q", w.fake.created, w.last())
		}
		w.fake.say("and again")
	}
}

func TestRejectedAndFailedCI(t *testing.T) {
	w := newWorld(t)
	w.agent.reviews = []string{rejected}
	w.fake.ci = []tracker.CI{{State: tracker.CIRunning}, {State: tracker.CIFailed, Logs: "boom"}}
	w.tick()
	w.expect("changes-requested", "approved")
	all := strings.Join(w.agent.prompts, "\n")
	if !strings.Contains(all, "boom") || !strings.Contains(all, "- broken") || w.agent.commits != 3 {
		t.Fatalf("commits %d, prompts %s", w.agent.commits, all)
	}
}

func TestCaps(t *testing.T) {
	w := newWorld(t)
	w.set(func(c *protocol.Config) { c.MaxRounds = 2 })
	w.agent.reviews = []string{rejected, rejected}
	w.tick()
	w.expect("changes-requested", "needs-human")
	w.tick()
	w.expect("changes-requested", "needs-human")

	failed := tracker.CI{State: tracker.CIFailed, Logs: "boom"}
	w.fake.ci = []tracker.CI{failed, failed, failed}
	w.fake.say("try again")
	w.tick()
	w.expect("changes-requested", "needs-human", "needs-human")
	// Job logs stay off the issue, which more people may be able to read.
	if !strings.Contains(w.last(), "CI is still failing after 2") || strings.Contains(w.last(), "boom") {
		t.Fatal(w.last())
	}
}

func TestBlockedThenAnswered(t *testing.T) {
	w := newWorld(t)
	w.agent.implement = func(context.Context, string) (string, error) {
		return `{"status":"blocked","summary":"unsure","question":"Which API?"}`, nil
	}
	w.tick()
	w.tick()
	w.expect("needs-human")
	if !strings.Contains(w.last(), "Which API?") {
		t.Fatal(w.last())
	}
	w.agent.implement = nil
	w.fake.say("v2")
	w.tick()
	w.expect("needs-human", "approved")
}

func TestCommentDuringARunIsNotLost(t *testing.T) {
	w := newWorld(t)
	w.agent.implement = func(_ context.Context, dir string) (string, error) {
		w.fake.say("one more thing")
		w.agent.implement = nil
		return w.agent.commit(dir), nil
	}
	w.tick()
	w.expect("approved")
	w.tick()
	w.expect("approved", "approved")
	w.tick()
	w.expect("approved", "approved")
}

func TestRestartMidRun(t *testing.T) {
	w := newWorld(t)
	w.agent.reviews = []string{rejected}
	// The server stops while the fix for the first review is being written.
	runs := 0
	ctx, stop := context.WithCancel(context.Background())
	w.agent.implement = func(run context.Context, dir string) (string, error) {
		if runs++; runs == 1 {
			return w.agent.commit(dir), nil
		}
		w.agent.commit(dir) // committed, never pushed
		stop()
		<-run.Done()
		return "", run.Err()
	}
	done := make(chan struct{})
	go func() { w.loop.Run(ctx); close(done) }()
	<-done
	w.expect("changes-requested")

	w.agent.implement = func(context.Context, string) (string, error) {
		return `{"status":"done","summary":"already done"}`, nil
	}
	w.start(w.loop.Git)
	w.tick()
	w.expect("changes-requested", "approved")
	if w.fake.created != 1 || w.loop.Issues()[0].Round != 1 {
		t.Fatalf("changes %d", w.fake.created)
	}
	w.tick()
	if got := w.loop.Issues()[0]; got.Round != 2 {
		t.Fatalf("round %d", got.Round)
	}
}

func TestRestartBeforeTheReview(t *testing.T) {
	w := newWorld(t)
	// The server stops after the push, while CI is running.
	for range 100_000 {
		w.fake.ci = append(w.fake.ci, tracker.CI{State: tracker.CIRunning})
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.loop.Run(ctx); close(done) }()
	for pushed := false; !pushed; {
		time.Sleep(time.Millisecond)
		w.fake.mu.Lock()
		pushed = w.fake.created == 1
		w.fake.mu.Unlock()
	}
	stop()
	<-done
	w.expect()
	w.fake.ci = nil

	w.start(w.loop.Git)
	w.tick()
	w.expect("approved")
	if len(w.agent.prompts) != 2 || w.fake.created != 1 { // only the review was left
		t.Fatalf("prompts %d, changes %d", len(w.agent.prompts), w.fake.created)
	}
}

func TestVerdictIsWrittenLater(t *testing.T) {
	w := newWorld(t)
	w.fake.fail["Comment"] = errors.New("down")
	w.tick()
	w.tick()
	w.expect()
	clear(w.fake.fail)
	w.tick()
	w.expect("approved")
	if got := w.fake.moves[len(w.fake.moves)-1]; got != tracker.InReview {
		t.Fatal("card left in", got)
	}
	w.tick()
	w.expect("approved")
	if len(w.agent.prompts) != 2 {
		t.Fatalf("agents ran again: %d", len(w.agent.prompts))
	}
}

func TestSavedCommentIsNotRepeated(t *testing.T) {
	w := newWorld(t)
	w.agent.reviews = []string{rejected}
	w.fake.lost = true
	w.tick()
	w.expect("changes-requested")
	w.fake.lost = false
	w.tick()
	w.expect("changes-requested", "approved")
}

func TestReopenedIssueStartsOverFromAKeptBranch(t *testing.T) {
	w := newWorld(t)
	w.tick()
	w.expect("approved")

	// Squash-merged, with the branch left in place.
	w.fake.merged = sh(w.fake.origin, "rev-parse", "issue-1")
	w.fake.changes["issue-1"] = false
	squashed := sh(w.fake.origin, "commit-tree", "issue-1^{tree}", "-p", "main", "-m", "squashed")
	sh(w.fake.origin, "update-ref", "refs/heads/main", squashed)
	w.fake.say("reopened: more, please")
	w.tick()
	w.expect("approved", "approved")
	if log := sh(w.fake.origin, "log", "--format=%s", "main..issue-1"); log != "file2" {
		t.Fatalf("branch holds %q", log)
	}

	w.fake.changes["issue-1"] = false
	w.fake.fail["Look"] = errors.New("unreadable")
	w.fake.say("again")
	w.tick()
	w.expect("approved", "approved", "needs-human")
}

func TestNewCommentReplacesAnUnwrittenOne(t *testing.T) {
	w := newWorld(t)
	w.fake.fail["Comment"] = errors.New("down")
	w.fake.fail["CI"] = errors.New("ci down")
	w.tick()
	clear(w.fake.fail)
	w.fake.say("new instructions")
	w.tick()
	w.expect("approved")
}

func TestCommentBeforeAbortDoesNotRestart(t *testing.T) {
	w := blocking(t)
	w.fake.say("stop, wrong approach")
	w.loop.Abort("g/p#1")
	w.loop.runs.Wait()
	w.tick()
	w.expect("needs-human")
}

func TestRunningIssueSurvivesAnIncompleteConfig(t *testing.T) {
	w := blocking(t)
	w.set(func(c *protocol.Config) { c.Scope = "" })
	w.loop.poll(context.Background())
	if got := w.loop.Issues(); len(got) != 1 || !got[0].Running {
		t.Fatalf("not listed: %+v", got)
	}
	w.set(func(c *protocol.Config) { c.Scope = "g" })
	w.loop.poll(context.Background())
	if got := w.loop.Issues(); len(got) != 1 || got[0].ID != "g/p#1" || !got[0].Running {
		t.Fatalf("%+v", got)
	}
	w.loop.Abort("g/p#1")
	w.loop.runs.Wait()
}

func TestBlockedCI(t *testing.T) {
	w := newWorld(t)
	w.fake.ci = []tracker.CI{{State: tracker.CIBlocked, Logs: "manual job"}}
	w.tick()
	w.expect("needs-human")
	if !strings.Contains(w.last(), "manual job") || len(w.agent.prompts) != 1 {
		t.Fatal(w.last())
	}
}

func TestFailedStepsAreNotAborted(t *testing.T) {
	for name, arrange := range map[string]func(*world){
		"agent": func(w *world) {
			w.agent.implement = func(context.Context, string) (string, error) { return "", errors.New("crashed") }
		},
		"CI verdict": func(w *world) {
			w.fake.ci = []tracker.CI{{State: tracker.CIBlocked}}
		},
		"CI": func(w *world) {
			w.config.Timeout = "1s"
			w.fake.ci = slices.Repeat([]tracker.CI{{State: tracker.CIRunning}}, 5000)
		},
	} {
		w := newWorld(t)
		arrange(w)
		w.tick()
		w.expect("needs-human")
		var failed, aborted bool
		w.mu.Lock()
		for _, e := range w.events {
			failed = failed || e.Status == protocol.Failed
			aborted = aborted || e.Status == protocol.Aborted
		}
		w.mu.Unlock()
		// A CI verdict fails its step too.
		if !failed || aborted {
			t.Error(name, w.output())
		}
	}
}

func TestLeavingTheBranchFails(t *testing.T) {
	w := newWorld(t)
	w.agent.implement = func(_ context.Context, dir string) (string, error) {
		sh(dir, "switch", "-c", "elsewhere")
		return w.agent.commit(dir), nil
	}
	w.tick()
	w.expect("needs-human")
	if w.fake.created != 0 || !strings.Contains(w.last(), "left branch") {
		t.Fatal(w.last())
	}
}

func TestAbortReplacesAnUnwrittenVerdict(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errAbort)
	issue := tracker.Issue{Repo: "g/p", Number: 1}
	j := &job{loop: w.loop, config: w.config, tracker: w.fake, issue: issue, unposted: "verdict"}
	if !j.finish(ctx, errors.New("comment: interrupted")) {
		t.Fatal("verdict kept for later")
	}
	w.expect("needs-human")
	if !strings.Contains(w.last(), "aborted") {
		t.Fatal(w.last())
	}
}

func TestMentionsAreDefused(t *testing.T) {
	w := newWorld(t)
	w.agent.implement = func(context.Context, string) (string, error) {
		return `{"status":"blocked","summary":"s","question":"@types/node or (@all)? mail a@b.de"}`, nil
	}
	w.tick()
	got := w.last()
	if strings.Contains(got, "@types") || strings.Contains(got, "@all") || !strings.Contains(got, "a@b.de") {
		t.Fatal(got)
	}
}

func TestCodeKeepsItsText(t *testing.T) {
	link := "https://www.npmjs.com/package/@types/node"
	if got := defuseMentions(link); got != link {
		t.Error("link changed:", got)
	}
	body := "ask @dev\n```sh\nnpm i @types/node\n```\nand `@media` but @me"
	got := defuseMentions(body)
	for _, kept := range []string{"npm i @types/node", "`@media`"} {
		if !strings.Contains(got, kept) {
			t.Error(got)
		}
	}
	if strings.Contains(got, "@dev") || strings.HasSuffix(got, "@me") {
		t.Error(got)
	}
	// An agent reading it back sees what was written.
	prompt := task(tracker.Issue{}, tracker.Repo{}, []tracker.Comment{{Body: got + "\n\u200b/close"}})
	if strings.ContainsRune(prompt, 0x200b) || !strings.Contains(prompt, "ask @dev") {
		t.Error(prompt)
	}
}

func TestQuickActionsAreDefused(t *testing.T) {
	w := newWorld(t)
	w.agent.implement = func(context.Context, string) (string, error) {
		return `{"status":"blocked","summary":"s","question":"ok?\n/close\n  /move g/other\n\r/assign @x"}`, nil
	}
	w.tick()
	for _, line := range strings.Split(w.last(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "/") {
			t.Fatalf("live command: %q", line)
		}
	}
	if !strings.Contains(w.last(), "/close") {
		t.Fatal(w.last())
	}
}

func TestFailures(t *testing.T) {
	answer := func(out string, err error) func(context.Context, string) (string, error) {
		return func(context.Context, string) (string, error) { return out, err }
	}
	tests := map[string]struct {
		arrange func(*world)
		want    string
	}{
		"agent error":    {func(w *world) { w.agent.implement = answer("", errors.New("crashed")) }, "crashed"},
		"not JSON":       {func(w *world) { w.agent.implement = answer("nope", nil) }, "not valid"},
		"unknown status": {func(w *world) { w.agent.implement = answer(`{"status":"maybe"}`, nil) }, "status is"},
		"no commit":      {func(w *world) { w.agent.implement = answer(`{"status":"done","summary":"hm"}`, nil) }, "without a new commit"},
		"no verdict":     {func(w *world) { w.agent.reviews = []string{`{}`} }, "approved is missing"},
		"clone":          {func(w *world) { w.fake.origin += "-gone" }, "git clone"},
		"unreadable":     {func(w *world) { w.fake.fail["Look"] = errors.New("no access") }, "no access"},
		"change":         {func(w *world) { w.fake.fail["Open"] = errors.New("no change") }, "no change"},
		"CI unavailable": {func(w *world) { w.fake.fail["CI"] = errors.New("ci down") }, "ci down"},
		"CI never ends": {func(w *world) {
			w.set(func(c *protocol.Config) { c.Timeout = "5s" })
			for range 10000 {
				w.fake.ci = append(w.fake.ci, tracker.CI{State: tracker.CIRunning})
			}
		}, "CI did not finish within 5s"},
		"agent never ends": {func(w *world) {
			w.set(func(c *protocol.Config) { c.Timeout = "5s" })
			w.agent.implement = func(ctx context.Context, _ string) (string, error) {
				<-ctx.Done()
				return "", context.Cause(ctx)
			}
		}, "did not finish within 5s"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			test.arrange(w)
			w.tick()
			w.expect("needs-human")
			if !strings.Contains(w.last(), test.want) {
				t.Fatalf("comment %q", w.last())
			}
		})
	}
}

func TestNoCI(t *testing.T) {
	w := newWorld(t)
	for range 1000 {
		w.fake.ci = append(w.fake.ci, tracker.CI{State: tracker.CINone})
	}
	w.tick()
	w.expect("approved")
	if !strings.Contains(w.output(), "no CI") {
		t.Fatal(w.output())
	}
}

// blocking starts a run whose agent waits to be cancelled.
func blocking(t *testing.T) *world {
	w := newWorld(t)
	started := make(chan struct{})
	w.agent.implement = func(ctx context.Context, _ string) (string, error) {
		close(started)
		<-ctx.Done()
		return "", context.Cause(ctx)
	}
	w.loop.poll(context.Background())
	<-started
	return w
}

func TestAbortByClient(t *testing.T) {
	w := blocking(t)
	w.loop.poll(context.Background()) // still running
	if issues := w.loop.Issues(); !issues[0].Running {
		t.Fatalf("%+v", issues)
	}
	if !w.loop.Abort("g/p#1") || w.loop.Abort("g/p#2") {
		t.Fatal("abort")
	}
	w.loop.runs.Wait()
	w.expect("needs-human")
	if !strings.Contains(w.last(), "aborted") {
		t.Fatal(w.last())
	}
	w.tick()
	w.expect("needs-human")
}

func TestIneligibleAborts(t *testing.T) {
	for name, change := range map[string]func(*world){
		"label removed": func(w *world) { w.fake.issues[0].Labels = nil },
		"closed":        func(w *world) { w.fake.issues[0].Closed = true },
		"scope changed": func(w *world) {
			w.fake.issues[0].Labels = nil
			w.set(func(c *protocol.Config) { c.Scope = "other" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := blocking(t)
			w.fake.mu.Lock()
			change(w)
			w.fake.mu.Unlock()
			w.loop.poll(context.Background())
			w.loop.runs.Wait()
			w.expect()
		})
	}
}

func TestUnreadIssueIsNotAborted(t *testing.T) {
	w := blocking(t)
	w.loop.mu.Lock()
	busy := maps.Clone(w.loop.running)
	w.loop.mu.Unlock()
	w.loop.abortIneligible(w.config, "me", busy, map[string]bool{}, nil)
	if !w.loop.Abort("g/p#1") {
		t.Fatal("run was gone")
	}
	w.loop.runs.Wait()
}

// An answer without the comment just written would start the same run again.
func TestForgottenCommentStopsTheIssue(t *testing.T) {
	w := newWorld(t)
	w.tick()
	w.expect("approved")
	w.fake.comments[1] = nil
	w.tick()
	if len(w.agent.prompts) != 2 {
		t.Fatalf("agents ran again: %d", len(w.agent.prompts))
	}
	if s := w.loop.Status(); !strings.Contains(strings.Join(s.Warnings, " "), "left alone") {
		t.Fatalf("%+v", s)
	}
}

// A run that ends while the issues are being read is not in the answer yet.
func TestRunEndingDuringAPollDoesNotRestart(t *testing.T) {
	w := blocking(t)
	w.loop.Tracker = func(harness.Harness) tracker.Tracker { return ending{w.fake, w} }
	w.tick()
	w.expect("needs-human")
	if len(w.agent.prompts) != 1 {
		t.Fatalf("agents ran again: %d", len(w.agent.prompts))
	}
}

type ending struct {
	*fake
	w *world
}

func (e ending) Poll(ctx context.Context, q tracker.Query) (tracker.Snapshot, error) {
	s, err := e.fake.Poll(ctx, q) // read before the run ends
	e.w.loop.Abort("g/p#1")
	e.w.loop.runs.Wait()
	return s, err
}

func TestWaitingForSetup(t *testing.T) {
	w := newWorld(t)
	w.set(func(c *protocol.Config) { c.Harness = "" })
	w.tick()
	if s := w.loop.Status(); len(s.Missing) != 1 || len(s.Warnings) != 1 || len(w.loop.Issues()) != 0 {
		t.Fatalf("%+v", s)
	}

	w.set(func(c *protocol.Config) { c.Harness = "fake" })
	w.agent.missing = true
	w.tick()
	w.expect()
	if s := w.loop.Status(); !strings.Contains(strings.Join(s.Warnings, " "), "found: none") {
		t.Fatalf("%+v", s)
	}
	w.agent.missing = false
	w.tick()
	w.expect("approved")
}

func TestParallel(t *testing.T) {
	w := blocking(t)
	w.fake.mu.Lock()
	second := w.fake.issues[0]
	second.Number = 2
	w.fake.issues = append(w.fake.issues, second, tracker.Issue{Repo: "g/p", Number: 3})
	w.fake.mu.Unlock()
	w.set(func(c *protocol.Config) { c.Parallel = 1 })
	w.loop.poll(context.Background())
	if w.loop.isRunning("g/p#2") || len(w.loop.Issues()) != 2 {
		t.Fatal("limit ignored, or an ineligible issue listed")
	}
	w.loop.Abort("g/p#1")
	w.loop.runs.Wait()
}

func TestPollProblems(t *testing.T) {
	w := newWorld(t)
	w.fake.fail["Poll"] = errors.New("no access")
	w.tick()
	w.tick()
	if s := w.loop.Status(); !strings.Contains(strings.Join(s.Warnings, " "), "no access") {
		t.Fatalf("%+v", s)
	}
	if strings.Count(w.output(), "no access") != 1 {
		t.Fatal("logged more than once")
	}
	clear(w.fake.fail)
	w.tick()
	if s := w.loop.Status(); len(s.Warnings) != 0 {
		t.Fatalf("%+v", s)
	}
}

func TestCleanUpProblems(t *testing.T) {
	w := newWorld(t)
	w.tick()
	w.fake.issues[0].Closed = true
	dir := filepath.Join(w.loop.Git.Root, "worktrees", "g", "p", "issue-1")
	w.loop.Git = &git.Git{Root: w.loop.Git.Root}
	if err := os.Remove(filepath.Join(w.loop.Git.Root, "repos", "g", "p.config.git")); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if _, err := os.Stat(dir); err != nil || !strings.Contains(w.output(), "remove worktree") {
		t.Fatal(w.output())
	}
}

func TestRunPollsAndWakes(t *testing.T) {
	w := newWorld(t)
	w.loop.Interval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.loop.Run(ctx); close(done) }()
	for len(w.fake.posted()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	w.fake.say("again")
	w.loop.Wake()
	w.loop.Wake()
	for len(w.fake.posted()) < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestLongCommentsAreCut(t *testing.T) {
	w := newWorld(t)
	home, _ := os.UserHomeDir()
	w.agent.implement = func(context.Context, string) (string, error) {
		return "", errors.New(home + "/secret " + strings.Repeat("x", 70_000))
	}
	w.tick()
	if body := w.last(); len(body) > 61_000 || strings.Contains(body, home) || !strings.Contains(body, "~/secret") {
		t.Fatalf("%d", len(body))
	}
	w.expect("needs-human")
}

func TestDeletedCommentIsReleasedByFeedback(t *testing.T) {
	w := newWorld(t)
	w.tick()
	w.expect("approved")
	w.fake.mu.Lock()
	w.fake.comments[1] = nil
	w.fake.mu.Unlock()
	w.tick() // the answer lacks the marker, and nothing new was said
	w.expect()
	w.fake.say("try again")
	w.tick()
	w.expect("approved")
}

func TestCommentDuringTheCIWaitReachesTheNextAgent(t *testing.T) {
	w := newWorld(t)
	w.fake.changes["issue-1"] = true
	sh(w.fake.origin, "branch", "issue-1", "main")
	w.fake.ci = []tracker.CI{{State: tracker.CIRunning}, {State: tracker.CIPassed}}
	w.loop.CIInterval = 100 * time.Millisecond
	done := make(chan struct{})
	go func() { w.tick(); close(done) }()
	for waiting := false; !waiting; {
		time.Sleep(time.Millisecond)
		w.fake.mu.Lock()
		waiting = len(w.fake.ci) == 1
		w.fake.mu.Unlock()
	}
	w.fake.say("a correction")
	<-done
	if len(w.agent.prompts) != 1 || !strings.Contains(w.agent.prompts[0], "a correction") {
		t.Fatalf("prompts %q", w.agent.prompts)
	}
}
