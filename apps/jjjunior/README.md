# jjjunior

Runs coding agents on issues from GitLab or GitHub: one implements, CI verifies, a second reviews adversarially, and a human has the final say. A headless Go server does the work; the bundled TUI watches and configures it. [SPEC.md](SPEC.md) describes the behaviour.

## Who does what

jjjunior decides what happens and when: the order of the steps, the round limit, parallel runs and aborting. It works out where each issue stands from the comments on it, and handles the clones, worktrees and its own push. Work that needs judgement or access to GitLab or GitHub goes to your harness, as a fresh agent in one of three roles:

| Role        | Does                                                                          | Cannot (deny rules)                           |
| ----------- | ----------------------------------------------------------------------------- | --------------------------------------------- |
| Tracker     | finds and reads issues, opens the change, waits for CI, comments, moves cards | edit files, `git push`                        |
| Implementer | writes and tests code and commits; may push and open the change               | nothing is denied                             |
| Reviewer    | reads the diff, runs the tests, approves or lists findings                    | edit files, `git push`, `gh`, `glab`, use MCP |

jjjunior checks the form of an agent's answer, not whether it is true. See [Security](#security) for what that and the deny rules do and do not protect.

## Setup

Runs on macOS, Linux and Windows (10 1803 or later). You need Go, git and access to your repositories over SSH or HTTPS (git clones over the URL your tracker reports: the SSH one first, then the HTTPS one; both must be on the issue's host or a subdomain of it).

jjjunior only runs the workflow. Reading issues, opening merge or pull requests, watching CI and commenting are done by your harness (`claude` or `opencode`), with whatever CLI (`glab`, `gh`) or MCP server you have set up. jjjunior does not install, configure or sign in to any of them. Set them up for your user rather than for one project: those calls run in an empty directory.

On Windows, install Claude Code natively (`claude.exe`; the npm `.cmd` shim is refused), and, for cloning over SSH, load your SSH key into `ssh-agent` and trust the host beforehand: nothing can be asked while jjjunior runs. Cloning over HTTPS uses your git credential helper instead.

```sh
pnpm nx run jjjunior:preview   # server and TUI; quitting the TUI stops both
```

Git LFS is not supported: the server runs git without hooks, so LFS objects would not be pushed.

Press `c` and set `scope` and `harness`. Then assign yourself an issue and give it the `jjjunior` label.

To keep runs going without a terminal, start the server on its own and attach the TUI when you like. On macOS and Linux:

```sh
pnpm nx run jjjunior:build
cd apps/jjjunior            # the server reads config.json from here
nohup dist/server > dist/server.log 2>&1 &   # nohup: outlives the terminal
dist/tui                    # quitting leaves runs going
```

On Windows, in PowerShell:

```powershell
pnpm nx run jjjunior:build
cd apps/jjjunior
Start-Process -WindowStyle Hidden dist/server.exe -RedirectStandardError dist/server.log
dist/tui.exe
```

## Configuration

`config.json` in the project root (`apps/jjjunior`, gitignored): the server reads it from the directory it starts in, or takes `--config <file>`. Edit it in the TUI, over the API, or by hand before the server starts.

| Key            | Default        | Meaning                                              |
| -------------- | -------------- | ---------------------------------------------------- |
| `scope`        |                | group, owner or repository path                      |
| `harness`      |                | `claude` or `opencode`                               |
| `assignee`     | signed-in user | whose issues to work on                              |
| `triggerLabel` | `jjjunior`     | label that opts an issue in                          |
| `maxRounds`    | `3`            | CI fixes per round, and review rounds                |
| `parallel`     | `2`            | issues worked on at once                             |
| `timeout`      | `60m`          | longest wait for one agent call, or for CI to finish |

## Working with it

- jjjunior comments on the issue when it is done or needs you. **Any comment from you restarts it**, including an answer to its question or "please change this" on the merge or pull request.
- The agent is told to read only comments from people with write access and to ignore bots.
- Every check for new work is an agent call, so jjjunior checks when it starts, every 15 minutes and after a run. Press `r` to check now. Comments and removed labels are noticed at the next check.
- `x` in the TUI aborts a run. Removing the label or your assignment does too. Closing the issue also removes its worktree.
- If a branch has diverged from origin, the comment names the worktree to fix or delete.
- State is read back from the issue and its merge or pull request, so restarting the server is safe.
- Clones and worktrees are in the user cache directory (`~/Library/Caches/jjjunior` on macOS, `~/.cache/jjjunior` on Linux, `%LocalAppData%\jjjunior` on Windows), and the API is the Unix socket `server.sock` there, readable only by you. On Windows that rests on the folder's permissions, so keep `--dir` inside your profile.
- Cards move on a board only if your CLI or MCP server is allowed to (`gh` needs the `project` scope).

## Security

Agents run unattended with your user's permissions. Only label issues whose text you trust, **including later edits by its author**: the issue's title and body reach the agents whoever wrote them.

**The implementer is not restricted.** It runs with your user's permissions and can push anywhere your account can, merge, or write to GitLab or GitHub in your name. It is told to push only its issue branch and never to comment or merge, but nothing enforces that: **protect your branches**, which is the guard.

The reviewer cannot use the edit tools, `git push`, `gh`, `glab` or MCP servers, ignores settings, hooks and plugins from the branch it judges, and its changes to the branch are discarded. The calls that read and write issues cannot edit files or push. These deny rules match how a command is written, so they limit mistakes and simple prompt injection; this is **not a sandbox**, because an agent with a shell can do whatever you can.

Leaving out comments from people without write access is likewise an instruction to the agent, not a filter in code. Be careful with public repositories.

## API

| Endpoint                     | Purpose                                           |
| ---------------------------- | ------------------------------------------------- |
| `GET /status`                | warnings, missing settings, harnesses found       |
| `GET /config`, `PUT /config` | read and change settings; omitted keys are kept   |
| `GET /issues`                | eligible issues with lane, round and change link  |
| `POST /issues/{id}/abort`    | abort a run; `id` is `repo#number`, URL-encoded   |
| `POST /refresh`              | check for issues now                              |
| `GET /events`                | server-sent events: step changes and agent output |

## Development

```sh
pnpm nx run jjjunior:typecheck
pnpm nx run jjjunior:test   # fails below 90% coverage
pnpm nx run jjjunior:dev    # the TUI on made-up runs: no issues, agents or config
```
