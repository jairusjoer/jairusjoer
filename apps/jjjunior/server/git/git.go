// Package git keeps one clone per repository and one worktree per issue.
package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/proc"
)

// Git manages clones and worktrees below Root. Operations on one repository
// never overlap.
type Git struct {
	Root  string
	locks sync.Map // clone directory → *sync.Mutex
}

// Ref names the worktree of an issue.
type Ref struct {
	Repo   string
	Number int
}

// Worktree is an issue's checkout.
type Worktree struct {
	Dir    string
	Branch string
	git    *Git
	clone  string
}

// Branch is the branch an issue is implemented on.
func Branch(number int) string { return "issue-" + strconv.Itoa(number) }

func (g *Git) paths(space string, ref Ref) (clone, worktree string, err error) {
	parts := strings.Split(ref.Repo, "/")
	if slices.ContainsFunc(parts, func(p string) bool { return p == "" || p == "." || p == ".." }) {
		return "", "", fmt.Errorf("unsafe repository path %q", ref.Repo)
	}
	repo := filepath.FromSlash(ref.Repo)
	return filepath.Join(g.Root, "repos", space, repo),
		filepath.Join(g.Root, "worktrees", space, repo, Branch(ref.Number)), nil
}

func (g *Git) lock(clone string) func() {
	mu, _ := g.locks.LoadOrStore(clone, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

// Agents can write anything into a repository, so the server's own git never
// runs hooks or a file system monitor from it.
// Worktree links stay absolute, which is what sanitize checks.
var safety = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "worktree.useRelativePaths=false"}

func run(ctx context.Context, dir string, args ...string) (string, error) {
	// Never stop to ask for credentials: there is nobody to answer.
	cmd := proc.Cmd{Dir: dir, Env: []string{"GIT_TERMINAL_PROMPT=0"}}
	out, err := proc.Run(ctx, cmd, "git", append(slices.Clone(safety), args...)...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Prepare clones and fetches as needed and returns the issue's worktree with
// its branch checked out and up to date. space separates providers.
func (g *Git) Prepare(ctx context.Context, space string, ref Ref, url, base string) (*Worktree, error) {
	clone, dir, err := g.paths(space, ref)
	if err != nil {
		return nil, err
	}
	defer g.lock(clone)()

	if !exists(filepath.Join(clone, ".git")) {
		// Clone aside first, so that an interrupted clone is never used.
		partial := clone + ".partial"
		if err := errors.Join(os.RemoveAll(partial), os.RemoveAll(clone), os.MkdirAll(filepath.Dir(clone), 0o700)); err != nil {
			return nil, err
		}
		if _, err := run(ctx, "", "clone", "--", url, partial); err != nil {
			return nil, err
		}
		config, err := os.ReadFile(filepath.Join(partial, ".git", "config"))
		if err != nil {
			return nil, err
		}
		if err := errors.Join(os.WriteFile(pristine(clone), config, 0o600), os.Rename(partial, clone)); err != nil {
			return nil, err
		}
	}
	w := &Worktree{Dir: dir, Branch: Branch(ref.Number), git: g, clone: clone}
	if err := w.sanitize(); err != nil {
		return nil, err
	}
	if _, err := run(ctx, clone, "fetch", "--prune", "origin"); err != nil {
		return nil, err
	}

	remote := "refs/remotes/origin/" + w.Branch
	_, noRemote := run(ctx, clone, "rev-parse", "--verify", "--quiet", remote)

	if !exists(filepath.Join(dir, ".git")) {
		if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(filepath.Dir(dir), 0o700)); err != nil {
			return nil, err
		}
		if _, err := run(ctx, clone, "worktree", "prune"); err != nil {
			return nil, err
		}
		args := []string{"worktree", "add", dir, w.Branch}
		if _, err := run(ctx, clone, "rev-parse", "--verify", "--quiet", "refs/heads/"+w.Branch); err != nil {
			start := remote
			if noRemote != nil {
				start = "origin/" + base
			}
			args = []string{"worktree", "add", "--no-track", "-b", w.Branch, dir, start}
		}
		if _, err := run(ctx, clone, args...); err != nil {
			return nil, err
		}
	}
	return w, w.update(ctx, base, remote, noRemote == nil)
}

// pristine is where the clone's configuration is kept as git wrote it.
func pristine(clone string) string { return clone + ".config" }

// Sanitize undoes what an agent may have changed in the repository's metadata
// and would take effect when the server runs git: remotes, filters and where
// the worktree points.
func (w *Worktree) Sanitize() error {
	defer w.git.lock(w.clone)()
	return w.sanitize()
}

func (w *Worktree) sanitize() error {
	config, err := os.ReadFile(pristine(w.clone))
	if err != nil {
		return fmt.Errorf("restore git config: %w", err)
	}
	// Replaced rather than written to, in case it has become a link.
	target := filepath.Join(w.clone, ".git", "config")
	if err := errors.Join(os.WriteFile(target+".jjjunior", config, 0o600), os.Rename(target+".jjjunior", target)); err != nil {
		return fmt.Errorf("restore git config: %w", err)
	}

	link, err := os.ReadFile(filepath.Join(w.Dir, ".git"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // not created yet
	}
	if err != nil {
		return err
	}
	gitDir, _ := strings.CutPrefix(strings.TrimSpace(string(link)), "gitdir: ")
	real, err := filepath.EvalSymlinks(gitDir)
	if err != nil {
		return fmt.Errorf("worktree %s: %w", w.Dir, err)
	}
	clone, err := filepath.EvalSymlinks(w.clone)
	if err != nil {
		return err
	}
	if filepath.Dir(real) != filepath.Join(clone, ".git", "worktrees") {
		return fmt.Errorf("worktree %s points outside its clone", w.Dir)
	}
	if err := os.RemoveAll(filepath.Join(real, "config.worktree")); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(real, "commondir"), []byte("../..\n"), 0o600)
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
	for _, operation := range []string{"merge", "rebase", "cherry-pick", "revert"} {
		_, _ = run(ctx, w.Dir, operation, "--abort") // fails when there is none
	}
	// A conflicted index without any of those would still block the stash.
	_, err = run(ctx, w.Dir, "reset", "--quiet")
	return err
}

// pushedRef remembers that the branch has been on the remote.
func (w *Worktree) pushedRef() string { return "refs/jjjunior/pushed/" + w.Branch }

// update stashes leftovers and fast-forwards to what was pushed meanwhile.
func (w *Worktree) update(ctx context.Context, base, remote string, pushed bool) error {
	if err := w.recover(ctx); err != nil {
		return err
	}
	current, err := run(ctx, w.Dir, "branch", "--show-current")
	if err != nil {
		return err
	}
	dirty, err := run(ctx, w.Dir, "status", "--porcelain")
	if err != nil {
		return err
	}
	if dirty != "" {
		if _, err := run(ctx, w.Dir, "stash", "push", "--include-untracked", "-m", "jjjunior leftovers"); err != nil {
			return err
		}
	}
	if current != w.Branch {
		if _, err := run(ctx, w.Dir, "switch", w.Branch); err != nil {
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

// Head is the checked out commit.
func (w *Worktree) Head(ctx context.Context) (string, error) {
	return run(ctx, w.Dir, "rev-parse", "HEAD")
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
	// Pushed first: if that fails, nothing has changed here either.
	ref := "refs/heads/" + w.Branch
	if _, err := run(ctx, w.Dir, "push", "--force-with-lease="+ref+":"+merged, "origin", "origin/"+base+":"+ref); err != nil {
		return err
	}
	if _, err := run(ctx, w.Dir, "reset", "--hard", "origin/"+base); err != nil {
		return err
	}
	_, err := run(ctx, w.Dir, "update-ref", w.pushedRef(), ref)
	return err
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

// Worktrees lists the existing worktrees of a space.
func (g *Git) Worktrees(space string) ([]Ref, error) {
	root := filepath.Join(g.Root, "worktrees", space)
	var refs []Ref
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		number, found := strings.CutPrefix(d.Name(), "issue-")
		n, convErr := strconv.Atoi(number)
		if !found || convErr != nil || !exists(filepath.Join(path, ".git")) {
			return nil
		}
		repo, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		refs = append(refs, Ref{Repo: filepath.ToSlash(repo), Number: n})
		return filepath.SkipDir
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return refs, err
}

// Remove deletes an issue's worktree and local branch.
func (g *Git) Remove(ctx context.Context, space string, ref Ref) error {
	clone, dir, err := g.paths(space, ref)
	if err != nil {
		return err
	}
	defer g.lock(clone)()
	if err := (&Worktree{Dir: dir, clone: clone}).sanitize(); err != nil {
		return err
	}
	if _, err := run(ctx, clone, "worktree", "remove", "--force", dir); err != nil {
		return err
	}
	_, _ = run(ctx, clone, "update-ref", "-d", "refs/jjjunior/pushed/"+Branch(ref.Number)) // may not exist
	_, err = run(ctx, clone, "branch", "-D", Branch(ref.Number))
	return err
}
