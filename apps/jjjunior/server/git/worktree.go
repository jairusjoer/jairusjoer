package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// Worktree is an issue's checkout.
type Worktree struct {
	Dir    string
	Branch string
	git    *Git
	clone  string
}

// Head is the checked out commit.
func (w *Worktree) Head(ctx context.Context) (string, error) {
	return run(ctx, w.Dir, "rev-parse", "HEAD")
}

// OnBranch reports an error unless the issue branch is checked out: commits made
// anywhere else would be judged but never pushed.
func (w *Worktree) OnBranch(ctx context.Context) error {
	current, err := run(ctx, w.Dir, "branch", "--show-current") // empty if detached
	if err == nil && current != w.Branch {
		err = fmt.Errorf("the agent left branch %s in %s; commits made elsewhere are not pushed", w.Branch, w.Dir)
	}
	return err
}

// HasCommits reports whether the branch has commits that since does not have.
func (w *Worktree) HasCommits(ctx context.Context, since string) (bool, error) {
	count, err := run(ctx, w.Dir, "rev-list", "--count", since+"..refs/heads/"+w.Branch)
	return count != "0", err
}

// Push publishes the issue branch.
func (w *Worktree) Push(ctx context.Context) error {
	defer w.git.lock(w.clone)()
	if err := w.sanitize(); err != nil {
		return err
	}
	ref := "refs/heads/" + w.Branch
	if _, err := run(ctx, w.Dir, "push", "origin", ref+":"+ref); err != nil {
		return err
	}
	_, err := run(ctx, w.Dir, "update-ref", w.pushedRef(), ref)
	return err
}

// StartOver moves a branch whose commits have been merged back to base, here
// and on the remote. merged is the commit the remote branch must still be at,
// so that nothing pushed since is lost.
func (w *Worktree) StartOver(ctx context.Context, base, merged string) error {
	defer w.git.lock(w.clone)()
	if err := w.sanitize(); err != nil {
		return err
	}
	// A fast-forward merge leaves the branch at base, and the remote one may be
	// gone, which the push below would take for a change to it.
	head, err := w.Head(ctx)
	if err != nil {
		return err
	}
	tip, err := run(ctx, w.Dir, "rev-parse", "origin/"+base)
	if err != nil || tip == head {
		return err
	}
	ref := "refs/heads/" + w.Branch
	// With the remote branch deleted there is nothing to push over.
	if _, err := run(ctx, w.Dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+w.Branch); err != nil {
		if _, err := run(ctx, w.Dir, "reset", "--hard", "origin/"+base); err != nil {
			return err
		}
		_, err := run(ctx, w.Dir, "update-ref", "-d", w.pushedRef())
		return err
	}
	// Pushed first: if that fails, nothing has changed here either.
	if _, err := run(ctx, w.Dir, "push", "--force-with-lease="+ref+":"+merged, "origin", "origin/"+base+":"+ref); err != nil {
		return err
	}
	if _, err := run(ctx, w.Dir, "reset", "--hard", "origin/"+base); err != nil {
		return err
	}
	_, err = run(ctx, w.Dir, "update-ref", w.pushedRef(), ref)
	return err
}

// Stash puts aside what was not committed, so that it is judged without it:
// only commits are pushed.
func (w *Worktree) Stash(ctx context.Context) error {
	defer w.git.lock(w.clone)()
	if err := w.sanitize(); err != nil {
		return err
	}
	if err := w.recover(ctx); err != nil {
		return err
	}
	return w.setAside(ctx)
}

// Restore puts the branch and its files back to commit, undoing whatever a
// read-only agent did anyway. Ignored files are kept.
func (w *Worktree) Restore(ctx context.Context, commit string) error {
	if err := w.Sanitize(); err != nil {
		return err
	}
	if err := w.recover(ctx); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"reset", "--hard"},
		{"clean", "-fd"},
		{"checkout", "--force", "-B", w.Branch, commit},
	} {
		if _, err := run(ctx, w.Dir, args...); err != nil {
			return err
		}
	}
	return nil
}

// update stashes leftovers and fast-forwards to what was pushed meanwhile.
func (w *Worktree) update(ctx context.Context, base, remote string, pushed bool) error {
	if err := w.recover(ctx); err != nil {
		return err
	}
	current, err := run(ctx, w.Dir, "branch", "--show-current")
	if err != nil {
		return err
	}
	if err := w.setAside(ctx); err != nil {
		return err
	}
	if current != w.Branch {
		args := []string{"switch", w.Branch}
		// An agent may have renamed or deleted it.
		if _, err := run(ctx, w.Dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+w.Branch); err != nil {
			start := "HEAD"
			if pushed {
				start = remote
			}
			args = []string{"switch", "--no-track", "-c", w.Branch, start}
		}
		if _, err := run(ctx, w.Dir, args...); err != nil {
			return err
		}
	}
	if !pushed {
		// A branch that was pushed and is gone was merged or thrown away.
		// Starting over keeps its commits out of the next change.
		if _, err := run(ctx, w.Dir, "rev-parse", "--verify", "--quiet", w.pushedRef()); err != nil {
			return nil
		}
		if _, err := run(ctx, w.Dir, "reset", "--hard", "origin/"+base); err != nil {
			return err
		}
		_, err := run(ctx, w.Dir, "update-ref", "-d", w.pushedRef())
		return err
	}
	// HEAD still being what the remote last had means nothing here is unpushed,
	// so a rewritten remote branch can simply be followed.
	last, _ := run(ctx, w.Dir, "rev-parse", "--verify", "--quiet", w.pushedRef()) // empty if never seen
	head, err := w.Head(ctx)
	if err != nil {
		return err
	}
	if _, err := run(ctx, w.Dir, "update-ref", w.pushedRef(), remote); err != nil {
		return err
	}
	if head == last {
		_, err := run(ctx, w.Dir, "reset", "--hard", remote)
		return err
	}
	if _, err := run(ctx, w.Dir, "merge-base", "--is-ancestor", remote, "HEAD"); err == nil {
		return nil // nothing new, or commits still to be pushed
	}
	if _, err := run(ctx, w.Dir, "merge", "--ff-only", remote); err != nil {
		return fmt.Errorf("branch %s in %s has diverged from origin; reconcile it there or delete the directory and the branch: %w", w.Branch, w.Dir, err)
	}
	return nil
}

// recover clears what a killed agent leaves behind. Nothing else is using the
// worktree when it is called.
func (w *Worktree) recover(ctx context.Context) error {
	gitDir, err := run(ctx, w.Dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(gitDir, "index.lock")); err != nil {
		return err
	}
	// Aborting would throw away conflicts that were resolved but not committed,
	// so they are kept with the leftovers first.
	if _, err := run(ctx, w.Dir, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); err == nil {
		// Fails while conflicts are unresolved, and then there is nothing to keep.
		if resolved, err := run(ctx, w.Dir, "stash", "create"); err == nil && resolved != "" {
			if err := w.keep(ctx, resolved); err != nil {
				return err
			}
		}
	}
	for _, operation := range []string{"merge", "rebase", "cherry-pick", "revert"} {
		_, _ = run(ctx, w.Dir, operation, "--abort") // fails when there is none
	}
	// A conflicted index without any of those would still block the stash.
	_, err = run(ctx, w.Dir, "reset", "--quiet")
	return err
}

// pushedRef remembers that the branch has been on the remote.
func (w *Worktree) pushedRef() string { return pushedRef(w.Branch) }

func pushedRef(branch string) string { return "refs/jjjunior/pushed/" + branch }

// keep holds on to a stash commit under a ref of the branch's own.
func (w *Worktree) keep(ctx context.Context, commit string) error {
	_, err := run(ctx, w.Dir, "update-ref", "refs/jjjunior/leftovers/"+w.Branch+"/"+commit, commit)
	return err
}

// setAside clears the worktree of what is not committed and keeps it under a
// ref of the branch's own. The stash itself is shared by every worktree of the
// clone, so another issue's agent could pop it.
func (w *Worktree) setAside(ctx context.Context) error {
	dirty, err := run(ctx, w.Dir, "status", "--porcelain", "--untracked-files=normal")
	if err != nil || dirty == "" {
		return err
	}
	before, _ := run(ctx, w.Dir, "rev-parse", "--verify", "--quiet", "refs/stash") // empty without one
	if _, err := run(ctx, w.Dir, "stash", "push", "--include-untracked", "--message", "jjjunior leftovers of "+w.Branch); err != nil {
		return err
	}
	stash, err := run(ctx, w.Dir, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil || stash == before {
		return nil // nothing that git would stash
	}
	if err := w.keep(ctx, stash); err != nil {
		return err
	}
	_, err = run(ctx, w.Dir, "stash", "drop", "--quiet")
	return err
}
