package git

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// orphaned reports whether dir is a worktree of a clone that has since been
// deleted, which leaves nothing for git to work with.
func orphaned(dir string) bool {
	link, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	gitDir, found := strings.CutPrefix(strings.TrimSpace(string(link)), "gitdir: ")
	_, err = os.Stat(gitDir)
	return found && errors.Is(err, fs.ErrNotExist)
}

// pristine is where the clone's configuration is kept as git wrote it. No
// repository's name may end in ".git", so it is never another one's clone.
func pristine(clone string) string { return clone + ".config.git" }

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
