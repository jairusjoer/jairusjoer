package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	for key, value := range map[string]string{
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com", "GIT_COMMITTER_NAME": "t",
		"GIT_COMMITTER_EMAIL": "t@example.com", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
	} {
		_ = os.Setenv(key, value)
	}
	os.Exit(m.Run())
}

func sh(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

func commit(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, dir, "add", "-A")
	sh(t, dir, "commit", "-m", name)
}

func TestStash(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	human := filepath.Join(root, "human")
	sh(t, root, "init", "--bare", "-b", "main", origin)
	sh(t, root, "init", "-b", "main", human)
	commit(t, human, "init")
	sh(t, human, "push", origin, "main")
	w, err := (&Git{Root: filepath.Join(root, "cache")}).Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main")
	if err != nil {
		t.Fatal(err)
	}
	forgotten := filepath.Join(w.Dir, "forgotten")
	if err := os.WriteFile(forgotten, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Stash(ctx); err != nil || exists(forgotten) {
		t.Fatal("still there", err)
	}
	// Kept for this branch only: the shared stash stays empty.
	kept, _ := run(ctx, w.Dir, "for-each-ref", "refs/jjjunior/leftovers/issue-1")
	if list, err := run(ctx, w.Dir, "stash", "list"); err != nil || list != "" || kept == "" {
		t.Fatal(list, kept, err)
	}
	// As after a fast-forward merge that deleted the branch.
	head, err := w.Head(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.StartOver(ctx, "main", head); err != nil {
		t.Fatal(err)
	}
}

func TestOuterRepositoryIsLeftAlone(t *testing.T) {
	outer := t.TempDir()
	sh(t, outer, "init", "-b", "main")
	inner := filepath.Join(outer, "inner")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := run(context.Background(), inner, "rev-parse", "HEAD", "--git-dir"); err == nil {
		t.Fatal("used the repository around it")
	}
}

func TestDeletedCloneIsRecovered(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	human := filepath.Join(root, "human")
	sh(t, root, "init", "--bare", "-b", "main", origin)
	sh(t, root, "init", "-b", "main", human)
	commit(t, human, "init")
	sh(t, human, "push", origin, "main")
	g := &Git{Root: filepath.Join(root, "cache")}
	first, second := Ref{"g/p", 1}, Ref{"g/p", 2}
	for _, ref := range []Ref{first, second} {
		if _, err := g.Prepare(ctx, ref, []string{origin}, "main"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(filepath.Join(g.Root, "repos")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Prepare(ctx, first, []string{origin}, "main"); err != nil {
		t.Fatal(err)
	}
	if err := g.Remove(ctx, second); err != nil {
		t.Fatal(err)
	}
	if refs, err := g.Worktrees(); err != nil || len(refs) != 1 || refs[0] != first {
		t.Fatal(refs, err)
	}
}

func TestResolvedMergeIsKept(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	human := filepath.Join(root, "human")
	sh(t, root, "init", "--bare", "-b", "main", origin)
	sh(t, root, "init", "-b", "main", human)
	commit(t, human, "init")
	sh(t, human, "push", origin, "main")
	g := &Git{Root: filepath.Join(root, "cache")}
	w, err := g.Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main")
	if err != nil {
		t.Fatal(err)
	}
	commit(t, w.Dir, "mine")
	commit(t, human, "theirs")
	sh(t, human, "push", origin, "main")
	sh(t, w.Dir, "fetch", "origin")
	sh(t, w.Dir, "merge", "--no-commit", "--no-ff", "origin/main")
	if err := w.Stash(ctx); err != nil {
		t.Fatal(err)
	}
	kept, err := run(ctx, w.Dir, "for-each-ref", "--format=%(refname)", "refs/jjjunior/leftovers/issue-1")
	if err != nil || kept == "" {
		t.Fatal("merge thrown away", err)
	}
	if files, err := run(ctx, w.Dir, "ls-tree", "--name-only", kept); err != nil || !strings.Contains(files, "theirs") {
		t.Fatal(files, err)
	}
}

func TestRemoteCommandsAreBounded(t *testing.T) {
	defer func(d time.Duration) { networkTimeout = d }(networkTimeout)
	networkTimeout = time.Nanosecond
	if _, err := run(context.Background(), t.TempDir(), "fetch"); err == nil || !strings.Contains(err.Error(), "no result within") {
		t.Fatal(err)
	}
}

func TestWorktrees(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	origin, human := filepath.Join(root, "origin.git"), filepath.Join(root, "human")
	sh(t, root, "init", "--bare", "-b", "main", origin)
	sh(t, root, "init", "-b", "main", human)
	commit(t, human, "init")
	sh(t, human, "remote", "add", "origin", origin)
	sh(t, human, "push", "origin", "main")

	g := &Git{Root: filepath.Join(root, "cache")}
	ref := Ref{"g/sub/p", 3}
	if refs, err := g.Worktrees(); err != nil || len(refs) != 0 {
		t.Fatal(refs, err)
	}
	prepare := func() (*Worktree, error) { return g.Prepare(ctx, ref, []string{origin}, "main") }
	w, err := prepare()
	if err != nil {
		t.Fatal(err)
	}
	if has, err := w.HasCommits(ctx, "origin/main"); has || err != nil {
		t.Fatal(has, err)
	}
	commit(t, w.Dir, "mine")
	if err := w.Push(ctx); err != nil {
		t.Fatal(err)
	}
	if refs, _ := g.Worktrees(); len(refs) != 1 || refs[0] != ref {
		t.Fatal(refs)
	}

	// A human pushes, and a run leaves files and another branch behind.
	sh(t, human, "fetch", "origin")
	sh(t, human, "switch", "issue-3")
	commit(t, human, "theirs")
	sh(t, human, "push", "origin", "issue-3")
	if err := os.WriteFile(filepath.Join(w.Dir, "leftover"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, w.Dir, "switch", "-c", "elsewhere")
	if w, err = prepare(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "theirs")); err != nil {
		t.Fatal("not fast-forwarded")
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "leftover")); err == nil {
		t.Fatal("leftover not stashed")
	}

	// Local commits that were never pushed stay.
	commit(t, w.Dir, "unpushed")
	head, _ := w.Head(ctx)
	if w, err = prepare(); err != nil {
		t.Fatal(err)
	}
	if now, _ := w.Head(ctx); now != head {
		t.Fatal("lost a commit")
	}
	commit(t, human, "diverging")
	sh(t, human, "push", "origin", "issue-3")
	if _, err := prepare(); err == nil || !strings.Contains(err.Error(), "diverged") {
		t.Fatal(err)
	}
	if err := w.Restore(ctx, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if err := w.Restore(ctx, "nope"); err == nil {
		t.Fatal("restored to nothing")
	}

	// A lost worktree directory is created again from the branch.
	if err := os.RemoveAll(w.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := prepare(); err != nil {
		t.Fatal(err)
	}
	if err := g.Remove(ctx, ref); err != nil {
		t.Fatal(err)
	}
	// Then it starts from what was pushed.
	w, err = prepare()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "diverging")); err != nil {
		t.Fatal("not started from origin")
	}
}

func TestUnsafePaths(t *testing.T) {
	g := &Git{Root: t.TempDir()}
	for _, repo := range []string{"../x", "a//b", ""} {
		if _, err := g.Prepare(context.Background(), Ref{repo, 1}, []string{"url"}, "main"); err == nil {
			t.Error(repo, "accepted")
		}
		if err := g.Remove(context.Background(), Ref{repo, 1}); err == nil {
			t.Error(repo, "removed")
		}
	}
}

// fixture is an origin with one commit and a Git to clone it with.
func fixture(t *testing.T) (g *Git, origin, root string) {
	t.Helper()
	root = t.TempDir()
	origin = filepath.Join(root, "origin.git")
	seed := filepath.Join(root, "seed")
	sh(t, root, "init", "--bare", "-b", "main", origin)
	sh(t, root, "init", "-b", "main", seed)
	commit(t, seed, "init")
	sh(t, seed, "push", origin, "main")
	return &Git{Root: filepath.Join(root, "cache")}, origin, root
}

func TestAgentsCannotHijackTheServersGit(t *testing.T) {
	ctx := context.Background()
	g, origin, root := fixture(t)
	w, err := g.Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main")
	if err != nil {
		t.Fatal(err)
	}
	commit(t, w.Dir, "work")

	// What a hostile agent could plant.
	clone := filepath.Join(g.Root, "repos", "g", "p")
	proof, elsewhere := filepath.Join(root, "proof"), filepath.Join(root, "elsewhere.git")
	sh(t, root, "init", "--bare", elsewhere)
	for _, hook := range []string{"pre-push", "post-checkout", "reference-transaction"} {
		if err := os.WriteFile(filepath.Join(clone, ".git", "hooks", hook), []byte("#!/bin/sh\ntouch "+proof+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sh(t, w.Dir, "config", "remote.origin.pushurl", elsewhere)

	if err := w.Push(ctx); err != nil {
		t.Fatal(err)
	}
	head, _ := w.Head(ctx)
	if err := w.Restore(ctx, head); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(proof); err == nil {
		t.Fatal("a hook ran")
	}
	sh(t, origin, "rev-parse", "--verify", "issue-1")

	// A worktree redirected to a repository of the agent's own is refused.
	if err := os.WriteFile(filepath.Join(w.Dir, ".git"), []byte("gitdir: "+elsewhere+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Sanitize(); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatal(err)
	}
}

func TestKilledAgentLeftovers(t *testing.T) {
	ctx := context.Background()
	g, origin, _ := fixture(t)
	prepare := func() *Worktree {
		w, err := g.Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main")
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := prepare()
	sh(t, w.Dir, "switch", "-c", "other")
	commit(t, w.Dir, "file")
	sh(t, w.Dir, "switch", "issue-1")
	if err := os.WriteFile(filepath.Join(w.Dir, "file"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, w.Dir, "add", "file")
	sh(t, w.Dir, "commit", "-m", "mine")
	cmd := exec.Command("git", "merge", "other")
	cmd.Dir = w.Dir
	if err := cmd.Run(); err == nil {
		t.Fatal("expected a conflict")
	}
	gitDir, err := run(ctx, w.Dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "index.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	prepare()
}

func TestMergedBranchStartsOver(t *testing.T) {
	ctx := context.Background()
	g, origin, _ := fixture(t)
	prepare := func() *Worktree {
		w, err := g.Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main")
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := prepare()
	commit(t, w.Dir, "merged")
	if err := w.Push(ctx); err != nil {
		t.Fatal(err)
	}
	sh(t, origin, "branch", "-D", "issue-1")
	w = prepare()
	if has, err := w.HasCommits(ctx, "origin/main"); err != nil || has {
		t.Fatal("old commits kept", err)
	}
	// And the next run's commits are not thrown away.
	commit(t, w.Dir, "new")
	if has, _ := prepare().HasCommits(ctx, "origin/main"); !has {
		t.Fatal("lost unpushed work")
	}
}

func TestStartOverSurvivesFailureAndInterruption(t *testing.T) {
	ctx := context.Background()
	g, origin, _ := fixture(t)
	prepare := func() *Worktree {
		w, err := g.Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main")
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := prepare()
	commit(t, w.Dir, "merged")
	if err := w.Push(ctx); err != nil {
		t.Fatal(err)
	}
	merged, _ := w.Head(ctx)

	// A protected branch refuses the push: nothing changes, and a retry works.
	hook := filepath.Join(origin, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := w.StartOver(ctx, "main", merged); err == nil {
		t.Fatal("push was refused")
	}
	if head, _ := prepare().Head(ctx); head != merged {
		t.Fatal("local branch moved")
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if err := w.StartOver(ctx, "main", merged); err != nil {
		t.Fatal(err)
	}

	// The server stopped after the push, before the local reset.
	sh(t, w.Dir, "reset", "--hard", merged)
	sh(t, w.Dir, "update-ref", "refs/jjjunior/pushed/issue-1", merged)
	if has, err := prepare().HasCommits(ctx, "origin/main"); err != nil || has {
		t.Fatal("stuck with the merged commits", err)
	}
}

func TestDeletedRemoteBranchStartsOver(t *testing.T) {
	ctx := context.Background()
	g, origin, _ := fixture(t)
	w, err := g.Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main")
	if err != nil {
		t.Fatal(err)
	}
	// Pushed by the agent itself, so never recorded, then squash-merged and deleted.
	commit(t, w.Dir, "merged")
	merged, _ := w.Head(ctx)
	if w, err = g.Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main"); err != nil {
		t.Fatal(err)
	}
	if err := w.StartOver(ctx, "main", merged); err != nil {
		t.Fatal(err)
	}
	if has, err := w.HasCommits(ctx, "origin/main"); has || err != nil {
		t.Fatal(has, err)
	}
}

func TestLostBranchIsRecreated(t *testing.T) {
	ctx := context.Background()
	g, origin, _ := fixture(t)
	prepare := func() *Worktree {
		w, err := g.Prepare(ctx, Ref{"g/p", 1}, []string{origin}, "main")
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := prepare()
	commit(t, w.Dir, "mine")
	sh(t, w.Dir, "branch", "-m", "feat/x")
	head, _ := w.Head(ctx)
	if now, _ := prepare().Head(ctx); now != head {
		t.Fatal("lost the renamed branch's commit")
	}
	if err := w.Push(ctx); err != nil {
		t.Fatal(err)
	}
	sh(t, w.Dir, "switch", "-c", "elsewhere", "origin/main")
	sh(t, w.Dir, "branch", "-D", "issue-1")
	if now, _ := prepare().Head(ctx); now != head {
		t.Fatal("not started from the pushed branch")
	}
	if err := w.OnBranch(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestConfigNamedRepositories(t *testing.T) {
	ctx := context.Background()
	g, origin, _ := fixture(t)
	prepare := func(repo string) {
		if _, err := g.Prepare(ctx, Ref{repo, 1}, []string{origin}, "main"); err != nil {
			t.Fatal(repo, err)
		}
	}
	prepare("g/p")
	// A clone from before the configuration was renamed.
	clone := filepath.Join(g.Root, "repos", "g", "p")
	if err := os.Rename(pristine(clone), clone+".config"); err != nil {
		t.Fatal(err)
	}
	prepare("g/p")
	for _, repo := range []string{"g/p.config", "g/p.partial", "g/p"} {
		prepare(repo)
	}
}
