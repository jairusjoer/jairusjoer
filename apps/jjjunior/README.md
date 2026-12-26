# jjjunior

Runs local agents (Claude Code or OpenCode) for cards on a GitLab group board (`GITLAB_GROUP`), with a human review at the end. The agent is selected with `AGENT_SERVICE` (`claude`, `opencode` or `llamacpp`, default `claude`); the GitLab server is selected with `GITLAB_URL` (default `https://gitlab.com`).

The board's lists are the columns issues move between: **work item statuses** (GitLab with the status widget, default) or **labels** (`BOARD_LISTS=label`, works on every GitLab — create the three labels and add them as lists). Moves are detected by polling one GraphQL query every 60 seconds. That query covers every project in the group, needs no webhook, tunnel or public endpoint, and misses nothing while the machine is off.

## Flow

Only issues that are **assigned to `ASSIGNEE`**, carry the **`TRIGGER_LABEL`** (`claude`, opt-in) and are in the **current iteration** are touched.

```text
To do ───────────▶ In progress   implementer agent (worktree, branch issue-<iid>, commits)
                     └─▶ push + draft MR ("Closes #iid", assigned to you)
                     └─▶ wait for CI; failed → job logs back to implementer (max MAX_ROUNDS attempts)
                  ▶ In Review     adversarial reviewer agent (read-only, fresh context)
                     ├─ rejected → findings comment → In progress → implementer (resumed)  … max MAX_ROUNDS
                     └─ approved → "✅ Loop completed" → stays In Review for the human

moved into In Review by a human ─▶ adversarial review of the existing branch (same loop from there)
```

Every outcome that needs a person ends up in **In Review** with a comment: approved, blocked on a question, review round cap reached, CI still failing, failed, or no commits. To retry or ask for changes, comment on the issue or review the MR, then move the issue back to **To do**. The next run reuses the branch and MR, and its prompt includes the issue discussion plus every unresolved MR comment (inline diff comments carry their file and line). Resolve threads that are done so they drop out of the prompt.

## Rules

| Board state                                                              | Action                        |
| ------------------------------------------------------------------------ | ----------------------------- |
| status **To do**                                                         | start implement ⇄ review loop |
| moved **into In Review** by a human                                      | start adversarial review      |
| closed, unassigned, label removed, or another status while an agent runs | abort agent                   |
| closed                                                                   | remove worktree               |

- The orchestrator's own status moves never trigger anything. It records them and skips poll data that is older than its last move.
- Agents write code and the orchestrator moves tickets: statuses, comments, push and MR are handled in code. Agents return JSON checked against a schema.
- CI gate: after each push the orchestrator waits for every pipeline on that commit (push and MR pipelines). Failed jobs' log tails go back to the implementer, which must fix the root cause and must not skip or disable tests. If no pipeline appears within 3 minutes, the repo is treated as having no CI. CI that has not finished after 30 minutes fails the run.
- Clones live in `repos/<project path>` and worktrees in `worktrees/` at the monorepo root by default (both gitignored); relocate them with `REPOS_DIR` / `WORKTREES_DIR`. Alternatively, `PROJECT_DIR` points JJJunior at an **existing checkout** it works in directly — uncommitted work there is stashed before each issue, branches are switched in place, and `MAX_PARALLEL=1` becomes mandatory. One git worktree per issue, at most `MAX_PARALLEL` runs at once, `AGENT_TIMEOUT_MIN` per agent.

## Prompts and stats

- The agents' system prompts are `prompts/implementer.md` and `prompts/reviewer.md`, read at startup. Edit them, or point `PROMPTS_DIR` at your own directory. The target repo's `CLAUDE.md` still applies on top.
- Every agent process's output is tee'd to a log file under `logs/` (`LOGS_DIR`, gitignored), one per agent call, named `<project>/<iid>-<phase>-<detail>.log`; stderr lines carry an `[err] ` prefix and each file ends with a `[run …]` marker. Read the current state of an implementation with `tail -f`, dig out errors after the fact, or audit aborted runs — captures survive timeouts, aborts and invalid-JSON crashes that the console never shows.
- With `AGENT_TUI=auto` (default) the console becomes a dashboard over the running agent processes, nx-style: every orchestrator line is appended above a list of runs with status, duration and the newest output line. `↑/↓` or `j`/`k` select a run, `space` opens its live log (scrollable, red for stderr), `esc` closes, `?` toggles the key reference, `ctrl+c` quits. Like nx's TUI it is off for piped output and CI; `AGENT_TUI=true`/`false` force it either way.
- Every finished run appends one JSON line to `stats.jsonl` (`STATS_FILE`, gitignored): outcome, model, wall time and per-call tokens, cost and turns. `pnpm nx run jjjunior:stats` prints outcome counts, success and first-pass rates, average review rounds, tokens, cost and duration, and the cache hit rate.

## Setup

```sh
glab auth login              # api scope; agents and orchestrator both use glab
cp .env.example .env
pnpm install && pnpm nx run jjjunior:typecheck
pnpm nx run jjjunior:dev    # Node ≥ 23.6 runs .ts natively
```

Pick the agent with `AGENT_SERVICE=claude`, `opencode` or `llamacpp` (default `claude`). The model follows the service: `CLAUDE_MODEL` (default `claude-sonnet-5-5`) or `OPENCODE_MODEL` (unset = OpenCode's default). Point `GITLAB_URL` at a self-hosted GitLab; the default `https://gitlab.com` is used otherwise. If that server serves TLS with a private CA, set `GIT_SSL_VERIFY=false` so git clone/push accept it (per invocation, nothing is changed machine-wide; glab's API calls validate independently).

When using OpenCode, note that it has no `--append-system-prompt`/`--json-schema` flags, so the role and the JSON output contract are carried in the prompt, and read-only reviews are enforced by instruction rather than by tool restrictions.

### llama.cpp backend

`AGENT_SERVICE=llamacpp` runs the agents through OpenCode against a local [llama.cpp](https://github.com/ggml-org/llama.cpp) server (`llama-server`). Register the server once as a custom OpenAI-compatible provider called `llamacpp` in your global OpenCode config (`~/.config/opencode/opencode.json`):

```json
{
  "providers": {
    "llamacpp": {
      "name": "llama.cpp",
      "settings": { "baseURL": "http://localhost:8080/v1" },
      "models": { "ternary-bonsai-2.5-27b": {} }
    }
  }
}
```

Then set `OPENCODE_MODEL` to the model the server serves (check `/v1/models`; llama.cpp serves one model instance at a time). A bare alias gets the `llamacpp/` prefix automatically, so `OPENCODE_MODEL=ternary-bonsai-2.5-27b` selects `llamacpp/ternary-bonsai-2.5-27b`.

Because that backend serves a single model instance, agent processes on the `llamacpp` service run **after each other** instead of concurrently: runs still overlap for git, GitLab and CI waits, but only one agent process holds the backend at a time (`SERIAL_AGENTS=true` forces this for every service; `SERIAL_AGENTS=false` turns it off). `MAX_PARALLEL=1` serializes agents too, but coarsely — it stalls every other issue during CI waits; the agent queue exists so only the backend-bound part waits.

## Code layout

Built on [Effect 4](https://effect.website): config is read through `Config` (`AppConfig`), shared state and prompts are `Context.Service` layers (`State`, `Prompts`), the agent (`claude`, `opencode` or `llamacpp`) runs through the `ChildProcessSpawner` gated by the `AgentQueue` (a semaphore that serializes agent processes when `serialAgents` is on), `git` and `glab` run through the `ChildProcessSpawner` too (interrupting a fiber kills the process), and every run is a fiber, so aborting an issue is a fiber interrupt and `MAX_PARALLEL` is a `Semaphore`. Labelled agent calls tee their process output through `AgentRuns` (`LOGS_DIR`, dashboard), and when `AGENT_TUI` is on the console is an [ink](https://github.com/vadimdemedes/ink) dashboard (`tui/app.ts`, written without JSX so Node's native TypeScript support can run it) fed by the same registry.

Create the `claude` label in the group once, then add it to any issue you want an agent to take.

## Known limits

- Run state is kept in memory. If the process dies mid-run, the issue stays in In progress; move it back to To do.
- When the process starts, issues already sitting in In Review are not reviewed. Only moves seen while it runs count.
