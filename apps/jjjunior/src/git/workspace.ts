import { basename, join } from 'node:path';
import { Effect, FileSystem, Semaphore } from 'effect';
import { AppConfig } from '../config/config.ts';
import type { Issue, Project } from '../gitlab/types.ts';
import { ExecError, run } from '../lib/exec.ts';

const git = (cwd: string, ...args: string[]) =>
  Effect.gen(function* () {
    const { gitSslVerify } = yield* AppConfig;
    return yield* run('git', withSslVerify(gitSslVerify, args), { cwd });
  });

/** `git -c http.sslVerify=…` prepended, so a private CA on a self-hosted instance can be allowed per call. */
const withSslVerify = (verify: boolean, args: string[]) => (verify ? args : ['-c', 'http.sslVerify=false', ...args]);

export const branchName = (issue: Issue) => `issue-${issue.iid}`;

/** Where a project's clone lives: the configured checkout in place-mode, or repos/<path>. */
const repoDir = (project: Project) =>
  Effect.gen(function* () {
    const c = yield* AppConfig;
    return c.projectDir ?? join(c.reposDir, project.path_with_namespace);
  });

/** Where an issue's work happens: the checkout itself in place-mode, else a dedicated worktree. */
const worktreeDir = (project: Project, issue: Issue) =>
  Effect.gen(function* () {
    const c = yield* AppConfig;
    if (c.projectDir !== null) return c.projectDir;
    const fs = yield* FileSystem.FileSystem;
    const { worktreesDir } = yield* AppConfig;
    const legacy = join(worktreesDir, `${basename(project.path_with_namespace)}-${issue.iid}`);
    if (yield* fs.exists(legacy)) return legacy; // worktrees created before namespaced names
    return join(worktreesDir, `${project.path_with_namespace.replaceAll('/', '__')}-${issue.iid}`);
  });

/** Serialises clone/fetch/worktree operations per repository. */
const locks = new Map<string, Semaphore.Semaphore>();
const withLock = <A, E, R>(repo: string, self: Effect.Effect<A, E, R>) => {
  const lock = locks.get(repo) ?? Semaphore.makeUnsafe(1);
  locks.set(repo, lock);
  return lock.withPermits(1)(self);
};

/** Ensure a clone and an issue worktree exist; reuse the branch on re-runs. */
export const prepareWorktree = (project: Project, issue: Issue) =>
  Effect.gen(function* () {
    const repo = yield* repoDir(project);
    return yield* withLock(repo, prepare(project, issue, repo));
  });

/** In-place mode: park uncommitted work, then hold the issue branch in the checkout. */
const prepareInPlace = (project: Project, issue: Issue, repo: string) =>
  Effect.gen(function* () {
    if ((yield* git(repo, 'status', '--porcelain')).trim()) {
      yield* git(repo, 'stash', 'push', '-u', '-m', `jjjunior ${branchName(issue)}`);
    }
    const branch = branchName(issue);
    const remote = `origin/${branch}`;
    const remoteExists = (yield* git(repo, 'ls-remote', '--heads', 'origin', branch)).trim() !== '';
    const current = (yield* git(repo, 'branch', '--show-current')).trim();
    if (current !== branch) {
      yield* git(repo, 'checkout', '-B', branch, remoteExists ? remote : `origin/${project.default_branch}`);
    } else if (remoteExists) {
      yield* git(repo, 'merge', '--ff-only', remote).pipe(
        Effect.mapError(
          (e) =>
            new ExecError({ message: `${e.message}\nBranch diverged from ${remote}; reset or delete it manually.` }),
        ),
      );
    }
    return repo;
  });

const prepare = (project: Project, issue: Issue, repo: string) =>
  Effect.gen(function* () {
    const fs = yield* FileSystem.FileSystem;
    const { gitSslVerify, projectDir } = yield* AppConfig;
    const inPlace = projectDir !== null;
    if (inPlace) {
      if (!(yield* fs.exists(join(repo, '.git')))) {
        return yield* new ExecError({ message: `PROJECT_DIR ${repo} is not a git checkout` });
      }
    } else if (!(yield* fs.exists(repo))) {
      yield* fs.makeDirectory(join(repo, '..'), { recursive: true });
      // https, not ssh: self-hosted GitLab servers often don't expose ssh; git's credential
      // helper (set up by glab auth login) supplies the token.
      yield* run('git', withSslVerify(gitSslVerify, ['clone', project.http_url_to_repo, repo]));
    }
    yield* git(repo, 'fetch', '--prune', 'origin');

    if (inPlace) return yield* prepareInPlace(project, issue, repo);

    const dir = yield* worktreeDir(project, issue);
    if (!(yield* fs.exists(dir))) {
      yield* addWorktree(repo, project, issue, dir);
      return dir;
    }
    // Pick up commits a human pushed meanwhile; fails loudly if the histories diverged.
    const remote = `origin/${branchName(issue)}`;
    const remoteExists = yield* git(dir, 'rev-parse', '--verify', '--quiet', remote).pipe(
      Effect.as(true),
      Effect.catch(() => Effect.succeed(false)),
    );
    if (remoteExists) {
      if ((yield* git(dir, 'status', '--porcelain')).trim()) yield* git(dir, 'stash', 'push', '-u', '-m', 'jjjunior');
      yield* git(dir, 'merge', '--ff-only', remote).pipe(
        Effect.mapError(
          (e) =>
            new ExecError({
              message: `${e.message}\nBranch diverged from ${remote}; reset or delete ${dir} manually.`,
            }),
        ),
      );
    }
    return dir;
  });

const addWorktree = (repo: string, project: Project, issue: Issue, dir: string) =>
  Effect.gen(function* () {
    const fs = yield* FileSystem.FileSystem;
    const { worktreesDir } = yield* AppConfig;
    const branch = branchName(issue);
    const remoteExists = (yield* git(repo, 'ls-remote', '--heads', 'origin', branch)).trim() !== '';
    const base = remoteExists ? `origin/${branch}` : `origin/${project.default_branch}`;
    yield* fs.makeDirectory(worktreesDir, { recursive: true });
    yield* git(repo, 'worktree', 'add', '-B', branch, dir, base);
  });

export const headSha = (dir: string) => git(dir, 'rev-parse', 'HEAD').pipe(Effect.map((s) => s.trim()));

export const push = (dir: string, issue: Issue) => git(dir, 'push', '-u', 'origin', branchName(issue));

export const hasCommits = (dir: string, project: Project) =>
  git(dir, 'rev-list', '--count', `origin/${project.default_branch}..HEAD`).pipe(Effect.map((s) => s.trim() !== '0'));

export const removeWorktree = (project: Project, issue: Issue) =>
  Effect.gen(function* () {
    const repo = yield* repoDir(project);
    yield* withLock(repo, remove(project, issue, repo));
  });

const remove = (project: Project, issue: Issue, repo: string) =>
  Effect.gen(function* () {
    const c = yield* AppConfig;
    if (c.projectDir !== null) {
      // The checkout is the workspace; release it by returning to the default branch.
      yield* git(repo, 'checkout', project.default_branch);
      return;
    }
    const fs = yield* FileSystem.FileSystem;
    const dir = yield* worktreeDir(project, issue);
    if (!(yield* fs.exists(dir))) return;
    yield* git(repo, 'worktree', 'remove', '--force', dir).pipe(
      Effect.catch(() => fs.remove(dir, { recursive: true, force: true })),
    );
    yield* git(repo, 'worktree', 'prune');
  });
