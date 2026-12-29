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
	"time"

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

// Branch is the branch an issue is implemented on.
func Branch(number int) string { return "issue-" + strconv.Itoa(number) }

func (g *Git) paths(ref Ref) (clone, worktree string, err error) {
	parts := strings.Split(ref.Repo, "/")
	if slices.ContainsFunc(parts, func(p string) bool { return p == "" || p == "." || p == ".." }) {
		return "", "", fmt.Errorf("unsafe repository path %q", ref.Repo)
	}
	repo := filepath.FromSlash(ref.Repo)
	return filepath.Join(g.Root, "repos", repo),
		filepath.Join(g.Root, "worktrees", repo, Branch(ref.Number)), nil
}

func (g *Git) lock(clone string) func() {
	mu, _ := g.locks.LoadOrStore(clone, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

// Agents can write anything into a repository, so the server's own git never
// runs hooks or a file system monitor from it.
// Worktree links stay absolute, which is what sanitize checks.
var safety = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "worktree.useRelativePaths=false",
	"-c", "core.longpaths=true"} // worktrees lie deep, and Windows stops at 260 characters

// networkTimeout bounds fetching and pushing. Cloning can take far longer, and
// is left to the caller's context.
var networkTimeout = 10 * time.Minute

func run(ctx context.Context, dir string, args ...string) (string, error) {
	if args[0] == "fetch" || args[0] == "push" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, networkTimeout, fmt.Errorf("no result within %s", networkTimeout))
		defer cancel()
	}
	// Never stop to ask for credentials: there is nobody to answer.
	cmd := proc.Cmd{Dir: dir, Env: []string{"GIT_TERMINAL_PROMPT=0"}}
	if dir != "" {
		// Should dir stop being a repository, one around it must not stand in.
		cmd.Env = append(cmd.Env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	}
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
// its branch checked out and up to date. urls are tried in order when cloning,
// so that a repository reachable over SSH and HTTPS is cloned over whichever
// works.
func (g *Git) Prepare(ctx context.Context, ref Ref, urls []string, base string) (*Worktree, error) {
	clone, dir, err := g.paths(ref)
	if err != nil {
		return nil, err
	}
	defer g.lock(clone)()

	if !exists(filepath.Join(clone, ".git")) {
		// Clone aside first, so that an interrupted clone is never used.
		partial := clone + ".partial.git"
		if len(urls) == 0 {
			return nil, fmt.Errorf("no clone URL for %s", ref.Repo)
		}
		var attempts []error
		cloned := false
		for _, url := range urls {
			if err := errors.Join(os.RemoveAll(partial), os.RemoveAll(clone), os.MkdirAll(filepath.Dir(clone), 0o700)); err != nil {
				return nil, err
			}
			if _, err := run(ctx, "", "clone", "--", url, partial); err != nil {
				attempts = append(attempts, err)
				continue
			}
			cloned = true
			break
		}
		if !cloned {
			return nil, fmt.Errorf("cloning %s: %w", ref.Repo, errors.Join(attempts...))
		}
		config, err := os.ReadFile(filepath.Join(partial, ".git", "config"))
		if err != nil {
			return nil, err
		}
		// Written first: a clone without it could never be used.
		if err := os.WriteFile(pristine(clone), config, 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(partial, clone); err != nil {
			return nil, err
		}
	}
	// Clones made before kept their configuration as clone.config, which can also
	// be another repository's clone, a directory.
	if info, err := os.Stat(clone + ".config"); err == nil && info.Mode().IsRegular() && !exists(pristine(clone)) {
		if err := os.Rename(clone+".config", pristine(clone)); err != nil {
			return nil, err
		}
	}
	w := &Worktree{Dir: dir, Branch: Branch(ref.Number), git: g, clone: clone}
	if orphaned(dir) { // added again below
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
	}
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

// Worktrees lists the existing worktrees.
func (g *Git) Worktrees() ([]Ref, error) {
	root := filepath.Join(g.Root, "worktrees")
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
func (g *Git) Remove(ctx context.Context, ref Ref) error {
	clone, dir, err := g.paths(ref)
	if err != nil {
		return err
	}
	defer g.lock(clone)()
	if orphaned(dir) {
		return os.RemoveAll(dir)
	}
	if err := (&Worktree{Dir: dir, clone: clone}).sanitize(); err != nil {
		return err
	}
	if _, err := run(ctx, clone, "worktree", "remove", "--force", dir); err != nil {
		return err
	}
	_, _ = run(ctx, clone, "update-ref", "-d", pushedRef(Branch(ref.Number))) // may not exist
	_, err = run(ctx, clone, "branch", "-D", Branch(ref.Number))
	return err
}
