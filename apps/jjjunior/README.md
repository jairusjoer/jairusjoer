# jjjunior

Runs coding agents on issues from GitLab or GitHub: one implements, CI verifies, a second reviews adversarially, and a human has the final say. A headless Go server does the work; the bundled TUI watches and configures it. [SPEC.md](SPEC.md) describes the behaviour.

## Setup

You need Go, git, `glab` or `gh` logged in, and `claude` or `opencode`. Git clones over SSH.

```sh
pnpm nx run jjjunior:preview   # server and TUI; quitting the TUI stops both
```

For a self-hosted instance set `GITLAB_HOST` or `GH_HOST`; otherwise `glab` and `gh` pick a host from the directory the server starts in.

Git LFS is not supported: the server runs git without hooks, so LFS objects would not be pushed.

Press `c` and set `provider`, `scope` and `harness`. Then assign yourself an issue and give it the `jjjunior` label.

To keep runs going without a terminal, start the server on its own and attach the TUI when you like:

```sh
pnpm nx run jjjunior:build
cd apps/jjjunior            # the server reads config.json from here
nohup dist/server > dist/server.log 2>&1 &   # nohup: outlives the terminal
dist/tui                    # quitting leaves runs going
```

## Configuration

`config.json` in the project root (`apps/jjjunior`, gitignored): the server reads it from the directory it starts in, or takes `--config <file>`. Edit it in the TUI, over the API, or by hand before the server starts.

| Key            | Default        | Meaning                                              |
| -------------- | -------------- | ---------------------------------------------------- |
| `provider`     |                | `gitlab` or `github`                                 |
| `scope`        |                | GitLab group, or GitHub owner or `owner/repo`        |
| `harness`      |                | `claude` or `opencode`                               |
| `assignee`     | the CLI's user | whose issues to work on                              |
| `triggerLabel` | `jjjunior`     | label that opts an issue in                          |
| `maxRounds`    | `3`            | CI fixes per round, and review rounds                |
| `parallel`     | `2`            | issues worked on at once                             |
| `timeout`      | `60m`          | longest wait for one agent call, or for CI to finish |

## Working with it

- jjjunior comments on the issue when it is done or needs you. **Any comment from you restarts it**, including an answer to its question or "please change this" on the merge or pull request.
- Only comments from you and others with write access are read. Bots are ignored.
- `x` in the TUI aborts a run. Removing the label or your assignment does too. Closing the issue also removes its worktree.
- If a branch has diverged from origin, the comment names the worktree to fix or delete.
- State is read back from the issue and its merge or pull request, so restarting the server is safe.
- Clones and worktrees are in the user cache directory (`~/Library/Caches/jjjunior`), and the API is the Unix socket `server.sock` there, readable only by you.
- GitHub project cards move only if `gh` has the `project` scope (`gh auth refresh -s project`).

## Security

Agents run unattended with your user's permissions. Only label issues whose text you trust, **including later edits by its author**: the issue's title and body reach the agents whoever wrote them.

The reviewer cannot use the edit tools, ignores settings, hooks and plugins from the branch it judges, and its changes to the branch are discarded. Both agents are denied `git push`, `gh` and `glab`. The deny rules match how a command is written, so your own hooks or wrappers that rewrite commands can get around them. All this limits mistakes and simple prompt injection; it is **not a sandbox**, because an agent with a shell can do whatever you can.

## API

| Endpoint                     | Purpose                                           |
| ---------------------------- | ------------------------------------------------- |
| `GET /status`                | warnings, missing settings, harnesses found       |
| `GET /config`, `PUT /config` | read and change settings; omitted keys are kept   |
| `GET /issues`                | eligible issues with lane, round and change link  |
| `POST /issues/{id}/abort`    | abort a run; `id` is `repo#number`, URL-encoded   |
| `GET /events`                | server-sent events: step changes and agent output |

## Development

```sh
pnpm nx run jjjunior:typecheck
pnpm nx run jjjunior:test   # fails below 90% coverage
pnpm nx run jjjunior:dev    # the TUI on made-up runs: no issues, agents or config
```
