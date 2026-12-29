package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/git"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/harness"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/tracker"
)

// job is one run of one issue: implement, CI and review until a verdict.
type job struct {
	loop     *Loop
	config   protocol.Config
	tracker  tracker.Tracker
	harness  harness.Harness
	issue    tracker.Issue
	change   *tracker.Change
	decision Decision
	seen     time.Time // newest human comment the implementer has been given
	cancel   context.CancelCauseFunc

	repo     tracker.Repo
	details  *tracker.Details // read for the run, and not yet given to an agent
	tree     *git.Worktree
	unposted string // a comment that could not be written
}

// look reads the issue in full. With a column, it also moves its card.
func (j *job) look(ctx context.Context, column string) (tracker.Details, error) {
	limited, cancel := tracker.Within(ctx, timeout(j.config))
	defer cancel()
	d, err := j.tracker.Look(limited, j.issue, column)
	if err == nil {
		j.issue.Title, j.issue.Body = d.Title, d.Body
	}
	return d, err
}

// fresh is what was just read for the run, or else read now.
func (j *job) fresh(ctx context.Context, column string) (tracker.Details, error) {
	if d := j.details; d != nil {
		j.details = nil
		return *d, nil
	}
	return j.look(ctx, column)
}

func (j *job) run(ctx context.Context) error {
	column := ""
	if j.decision.Action == Implement {
		column = tracker.InProgress
	}
	details, err := j.look(ctx, column)
	if err != nil {
		return err
	}
	j.repo, j.change, j.details = details.Repo, details.Change, &details
	ref := git.Ref{Repo: j.issue.Repo, Number: j.issue.Number}
	if err = j.prepare(ctx, ref); err != nil {
		return err
	}

	if j.change == nil {
		if err := j.dropMerged(ctx, details.MergedHead); err != nil {
			return err
		}
	}

	action, round, fixes := j.decision.Action, j.decision.Round, 0
	var fix, summary string // what the implementer must fix, and what it last said
	for {
		if action == Implement {
			result, done, err := j.implement(ctx, fix)
			if err != nil || done {
				return err
			}
			summary, action = result, Verify
		}

		sha, err := j.publish(ctx)
		if err != nil {
			return err
		}
		ci, err := j.waitForCI(ctx, sha)
		if err != nil {
			return err
		}
		j.details = nil // the wait can be long, so the next agent reads the issue again
		if ci.State == tracker.CIBlocked {
			return j.post(ctx, NeedsHuman, sha, round, fmt.Sprintf("⏸️ CI needs you: %s\n\n%s\n\n_Comment to continue._", ci.Logs, j.change.URL))
		}
		if ci.State == tracker.CIFailed {
			fixes++
			if fixes > j.config.MaxRounds {
				return j.post(ctx, NeedsHuman, sha, round, fmt.Sprintf("⚠️ CI is still failing after %d fixes. The job logs are at %s", j.config.MaxRounds, j.change.URL))
			}
			fix = "CI failed for your last commit. Find the root cause and fix it; do not skip, disable or weaken tests or CI jobs. " +
				"If the failure has nothing to do with the change, report \"blocked\" and explain. Failed job logs:\n\n" + ci.Logs
			action = Implement
			continue
		}

		verdict, err := j.review(ctx, sha, summary)
		if err != nil {
			return err
		}
		round++
		if *verdict.Approved {
			return j.post(ctx, Approved, sha, round, fmt.Sprintf("✅ **Approved**, ready for your review: %s\n\n%s\n\n**Reviewer verification**\n\n%s",
				j.change.URL, summary, verdict.Verification))
		}
		findings := fmt.Sprintf("**Review round %d/%d: changes requested**\n\n%s\n\n**Reviewer verification**\n\n%s",
			round, j.config.MaxRounds, verdict.Findings, verdict.Verification)
		if round >= j.config.MaxRounds {
			return j.post(ctx, NeedsHuman, sha, round, "⚠️ No approval within the round limit.\n\n"+findings)
		}
		if err := j.post(ctx, ChangesRequested, sha, round, "🔁 "+findings); err != nil {
			return err
		}
		fix = "An adversarial reviewer rejected the branch. Address every finding, or explain in your summary why one is wrong.\n\n" + verdict.Findings
		action, fixes = Implement, 0
	}
}

// prepare sets up the worktree, which may have to clone first.
func (j *job) prepare(ctx context.Context, ref git.Ref) (err error) {
	limited, cancel := context.WithTimeoutCause(ctx, timeout(j.config), fmt.Errorf("the repository was not ready within %s", j.config.Timeout))
	defer cancel()
	j.tree, err = j.loop.Git.Prepare(limited, ref, j.repo.CloneURLs, j.repo.DefaultBranch)
	return err
}

// dropMerged starts the branch over if all it holds was merged before, as when
// an issue is reopened and the branch was kept.
func (j *job) dropMerged(ctx context.Context, merged string) error {
	if merged == "" {
		return nil
	}
	head, err := j.tree.Head(ctx)
	if err != nil || head != merged {
		return err
	}
	return j.tree.StartOver(ctx, j.repo.DefaultBranch, merged)
}

// implement runs the implementer. done means the run is over: it needs a human.
func (j *job) implement(ctx context.Context, fix string) (summary string, done bool, err error) {
	details, err := j.fresh(ctx, tracker.InProgress)
	if err != nil {
		return "", false, err
	}
	comments := details.Comments
	j.seen = Infer(Facts{Comments: comments}).Seen

	var result implementation
	if err := j.agent(ctx, "implement", harness.Request{
		SystemPrompt: implementerPrompt, Prompt: implementPrompt(j.issue, j.repo, comments, fix), Schema: implementationSchema,
	}, &result); err != nil {
		return "", false, err
	}
	sha, err := j.tree.Head(ctx)
	if err != nil {
		return "", false, err
	}
	if result.Status == "blocked" {
		question := result.Question
		if question == "" {
			question = result.Summary
		}
		return "", true, j.post(ctx, NeedsHuman, "", j.decision.Round, "❓ **I need input** before continuing:\n\n"+question+"\n\n_Answer in a comment to resume._")
	}

	if err := j.tree.OnBranch(ctx); err != nil {
		return "", false, err
	}
	base := "origin/" + j.repo.DefaultBranch
	if j.change != nil {
		base = j.change.Head
	}
	committed, err := j.tree.HasCommits(ctx, base)
	if err != nil {
		return "", false, err
	}
	// Nothing new is fine if an earlier run left commits nobody has reviewed.
	if !committed && (j.change == nil || j.change.Head == j.decision.Reviewed || fix != "") {
		return "", true, j.post(ctx, NeedsHuman, sha, j.decision.Round, "⚠️ The agent reported done without a new commit.\n\n"+result.Summary)
	}
	return result.Summary, false, nil
}

// publish pushes the branch and makes sure there is a change for it.
func (j *job) publish(ctx context.Context) (string, error) {
	if err := j.tree.Push(ctx); err != nil {
		return "", err
	}
	sha, err := j.tree.Head(ctx)
	if err != nil {
		return "", err
	}
	if j.change == nil {
		limited, cancel := tracker.Within(ctx, timeout(j.config))
		defer cancel()
		change, err := j.tracker.Open(limited, j.issue, j.tree.Branch, j.repo.DefaultBranch)
		if err != nil {
			return "", err
		}
		j.change = &change
	}
	j.change.Head = sha // the service may not have caught up yet
	return sha, nil
}

func (j *job) waitForCI(ctx context.Context, sha string) (ci tracker.CI, err error) {
	id := j.step("CI " + sha[:min(8, len(sha))])
	defer func() {
		// A verdict is not an error of the wait, but the step did not succeed.
		outcome := err
		switch {
		case err != nil:
		case ci.State == tracker.CIFailed:
			outcome = errors.New("CI failed")
		case ci.State == tracker.CIBlocked:
			outcome = errors.New("CI needs a person")
		}
		id.end(ctx, outcome)
	}()

	// A new name: the step is ended by the run's context, which only an abort cancels.
	limited, cancel := context.WithTimeoutCause(ctx, timeout(j.config), fmt.Errorf("CI did not finish within %s", j.config.Timeout))
	defer cancel()
	errorsInARow := 0
	for {
		// The call itself waits for CI to finish.
		ci, err = j.tracker.CI(limited, j.issue.Repo, *j.change)
		switch {
		case limited.Err() != nil:
			return ci, context.Cause(limited)
		case err != nil:
			if errorsInARow++; errorsInARow > 3 {
				return ci, err
			}
			id.output("error", err.Error())
		case ci.State == tracker.CINone:
			id.output("log", "no CI for this repository")
			return ci, nil
		case ci.State == tracker.CIFailed || ci.State == tracker.CIBlocked:
			id.output("error", ci.Logs)
			return ci, nil
		case ci.State == tracker.CIPassed:
			id.output("success", "All checks passed.")
			return ci, nil
		default:
			errorsInARow = 0
		}
		select {
		case <-limited.Done():
			return ci, context.Cause(limited)
		case <-time.After(j.loop.CIInterval):
		}
	}
}

func (j *job) review(ctx context.Context, sha, summary string) (review, error) {
	var verdict review
	details, err := j.fresh(ctx, "")
	if err != nil {
		return verdict, err
	}
	comments := details.Comments
	if err := j.tree.Stash(ctx); err != nil {
		return verdict, err
	}
	err = j.agent(ctx, "review", harness.Request{
		SystemPrompt: reviewerPrompt, Prompt: reviewPrompt(j.issue, j.repo, comments, summary), Schema: reviewSchema, Role: harness.Reviewer,
	}, &verdict)
	// Whatever the reviewer changed must not reach the branch.
	if restoreErr := j.tree.Restore(context.WithoutCancel(ctx), sha); restoreErr != nil {
		return verdict, errors.Join(err, restoreErr)
	}
	return verdict, err
}

// agent runs the harness as one step and decodes its answer into out.
func (j *job) agent(ctx context.Context, title string, req harness.Request, out result) (err error) {
	s := j.step(title)
	defer func() { s.end(ctx, err) }()
	limited, cancel := context.WithTimeoutCause(ctx, timeout(j.config), fmt.Errorf("the agent did not finish within %s", j.config.Timeout))
	defer cancel()

	events := make(chan harness.Event)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for e := range events {
			if e.Kind == "tokens" {
				s.event.Tokens, s.event.Cost = e.Tokens, e.Cost
				s.loop.Emit(s.event)
				continue
			}
			s.output(e.Kind, e.Text)
		}
	}()
	req.Dir = j.tree.Dir
	answer, err := j.harness.Run(limited, req, events)
	close(events)
	<-drained
	// Before the server runs git again.
	err = errors.Join(err, j.tree.Sanitize())
	if err != nil {
		return err
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("the agent's result is not valid: %w", err)
	}
	if err := out.valid(); err != nil {
		return fmt.Errorf("the agent's result is not valid: %w", err)
	}
	return nil
}
