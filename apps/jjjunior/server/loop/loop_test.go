package loop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/provider"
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
	refs, err := w.loop.Git.Worktrees("fake")
	if err != nil || len(refs) != 0 {
		t.Fatalf("worktrees %v %v\n%s", refs, err, w.output())
	}
}

func TestRejectedAndFailedCI(t *testing.T) {
	w := newWorld(t)
	w.agent.reviews = []string{rejected}
	w.fake.ci = []provider.CI{{State: provider.CIRunning}, {State: provider.CIFailed, Logs: "boom"}}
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

	failed := provider.CI{State: provider.CIFailed, Logs: "boom"}
	w.fake.ci = []provider.CI{failed, failed, failed}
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
		w.fake.ci = append(w.fake.ci, provider.CI{State: provider.CIRunning})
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
	if got := w.fake.moves[len(w.fake.moves)-1]; got != provider.InReview {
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
	w.fake.fail["MergedHead"] = errors.New("merged unknown")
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
	w.fake.ci = []provider.CI{{State: provider.CIBlocked, Logs: "manual job"}}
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
			w.fake.ci = []provider.CI{{State: provider.CIBlocked}}
		},
		"CI": func(w *world) {
			w.config.Timeout = "1s"
			w.fake.ci = slices.Repeat([]provider.CI{{State: provider.CIRunning}}, 5000)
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
	issue := provider.Issue{Repo: "g/p", Number: 1}
	j := &job{loop: w.loop, provider: w.fake, issue: issue, unposted: "verdict"}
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
	prompt := task(provider.Issue{}, provider.Repo{}, []provider.Comment{{Body: got + "\n\u200b/close"}})
	if strings.ContainsRune(prompt, 0x200b) || !strings.Contains(prompt, "ask @dev") {
		t.Error(prompt)
	}
}

func TestShortTimeoutWithoutCI(t *testing.T) {
	w := newWorld(t)
	w.config.Timeout = "2s"
	w.fake.ci = slices.Repeat([]provider.CI{{State: provider.CINone}}, 5000)
	w.loop.NoCI = time.Minute
	w.tick()
	w.expect("approved")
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
		"repo":           {func(w *world) { w.fake.fail["Repo"] = errors.New("no repo") }, "no repo"},
		"change":         {func(w *world) { w.fake.fail["EnsureChange"] = errors.New("no change") }, "no change"},
		"CI unavailable": {func(w *world) { w.fake.fail["CI"] = errors.New("ci down") }, "ci down"},
		"CI never ends": {func(w *world) {
			w.set(func(c *protocol.Config) { c.Timeout = "300ms" })
			for range 10000 {
				w.fake.ci = append(w.fake.ci, provider.CI{State: provider.CIRunning})
			}
		}, "CI did not finish within 300ms"},
		"agent never ends": {func(w *world) {
			w.set(func(c *protocol.Config) { c.Timeout = "300ms" })
			w.agent.implement = func(ctx context.Context, _ string) (string, error) {
				<-ctx.Done()
				return "", context.Cause(ctx)
			}
		}, "did not finish within 300ms"},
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
		w.fake.ci = append(w.fake.ci, provider.CI{State: provider.CINone})
	}
	w.fake.fail["MoveCard"] = errors.New("no board")
	w.tick()
	w.expect("approved")
	if !strings.Contains(w.output(), "no CI") || !strings.Contains(w.output(), "card not moved") {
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

func TestLaggingListDoesNotAbort(t *testing.T) {
	w := blocking(t)
	issue := w.fake.issues[0]
	w.fake.mu.Lock()
	w.fake.issues[0].Assignees = []string{"me"}
	w.fake.issues = []provider.Issue{issue}
	w.fake.issues[0].Closed = false
	w.fake.fail["Issue"] = errors.New("unknown")
	w.fake.mu.Unlock()
	w.loop.abortIneligible(context.Background(), w.config, w.fake, "me", map[string]bool{})
	if !w.loop.Abort("g/p#1") {
		t.Fatal("run was gone")
	}
	w.loop.runs.Wait()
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
	w.fake.issues = append(w.fake.issues, second, provider.Issue{Repo: "g/p", Number: 3})
	w.fake.mu.Unlock()
	w.set(func(c *protocol.Config) { c.Parallel = 1 })
	w.loop.poll(context.Background())
	if _, running := w.loop.job("g/p#2"); running || len(w.loop.Issues()) != 2 {
		t.Fatal("limit ignored, or an ineligible issue listed")
	}
	w.loop.Abort("g/p#1")
	w.loop.runs.Wait()
}

func TestPollProblems(t *testing.T) {
	w := newWorld(t)
	for _, method := range []string{"User", "Issues", "FindChange", "Comments"} {
		w.fake.fail = map[string]error{method: errors.New(method + " broke")}
		w.tick()
		w.tick()
		if s := w.loop.Status(); !strings.Contains(strings.Join(s.Warnings, " "), method+" broke") {
			t.Fatalf("%s: %+v", method, s)
		}
	}
	if strings.Count(w.output(), "Issues broke") != 1 {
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
	dir := filepath.Join(w.loop.Git.Root, "worktrees", "fake", "g", "p", "issue-1")
	w.loop.Git = &git.Git{Root: w.loop.Git.Root}
	if err := os.Remove(filepath.Join(w.loop.Git.Root, "repos", "fake", "g", "p.config")); err != nil {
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
