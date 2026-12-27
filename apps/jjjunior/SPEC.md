# jjjunior rewrite: specification

Source of truth for the rewrite. It expands [requirements.md](requirements.md) with behaviour carried over from the TypeScript implementation.

Tags: `[R]` stated in the requirements, `[C]` carried over from the current code, `[P]` proposed here and not yet confirmed. Open questions are in [section 12](#12-open-questions).

## 1. Purpose

jjjunior runs coding agents on issues from GitLab or GitHub. An agent implements, CI verifies, a second agent reviews adversarially, and a human has the final say.

The rewrite is a clean break: no compatibility with the old `.env`, `stats.jsonl`, worktree names or code.

## 2. Goals and non-goals

Goals:

- Headless Go server that any client (TUI, GUI, web) can steer `[R]`
- GitLab and GitHub from the start; more providers are simple to add `[R]`
- Claude Code and OpenCode from the start; more harnesses are simple to add `[R]`
- No database or state file; state is inferred from issues and PRs/MRs `[R]`
- Minimal configuration with sane defaults `[R]`

Non-goals for the first version `[P]`: model selection `[R]`, web or desktop GUI, webhooks, remote access, multiple users, merging PRs/MRs, stats and cost reporting.

## 3. Code principles and layout

The server and TUI are simple, easy to read and use, and well organised, without over-engineering. `[R]` Where this spec and simplicity conflict, raise it instead of adding machinery.

- Plain Go and the standard library. The only third-party dependencies are the TUI's Charm libraries.
- One package per concern, one file per implementation. Code reads top-down: `main.go` wires everything up in one place.
- Interfaces only where there are two or more implementations (provider, harness). No dependency injection framework, plugin system or event bus.
- Implementations are listed in a plain map, with no self-registration.
- No abstraction, option or setting until something needs it.
- Errors are wrapped with context and returned; they are logged once, at the top.
- Names match this spec (lane, marker, step, provider, harness), so the code can be read alongside it.

```text
apps/jjjunior/
  server/
    main.go        flags, wiring, shutdown
    api/           HTTP handlers, event stream
    config/        load, save, validate
    loop/          poll, lane inference, run (implement, CI, review)
      prompts/     implementer.md, reviewer.md (embedded)
    provider/      provider.go, gitlab.go, github.go
    harness/       harness.go, claude.go, opencode.go
    git/           clones and worktrees
    proc/          runs external programs
  tui/             main.go, client.go, model.go, view.go, form.go
  protocol/        JSON types shared by server and TUI
  go.mod           one module, two binaries
  package.json     name, version and Nx targets only
```

Lane inference is a pure function from issue and PR/MR facts to a lane, so it is tested as a table with no fakes.

`src/`, `tests/`, `prompts/`, `tsconfig.json`, `.env.example` and the npm dependencies are removed.

## 4. Architecture

```text
tui / gui / web ──HTTP + SSE──▶ server ──▶ provider (GitLab | GitHub)
                                   ├─────▶ harness  (Claude Code | OpenCode)
                                   └─────▶ git (clones, worktrees)
```

- The server owns all logic and config. Clients only render state and send commands. `[R]`
- The server runs without a client or TTY. `[R]`
- Run state lives in memory only and is rebuilt from the provider after a restart. `[R]`
- Orchestrator code writes to the provider (lanes, comments, push, PR/MR). Agents only edit and commit code. `[C]`

## 5. Workflow

### 5.1 Eligibility

An issue is handled only if it is open, assigned to `assignee` and carries `triggerLabel`. `[C]`

### 5.2 Inferring the lane `[R]`

The lane is derived on every poll from observable facts, not from work item statuses. Proposed derivation `[P]`, first match wins:

| Facts                                               | Lane   | Action              |
| --------------------------------------------------- | ------ | ------------------- |
| Issue closed                                        | done   | remove worktree     |
| Human feedback newer than the last jjjunior marker  | rework | run implementer     |
| Last marker is `approved` or `needs-human`          | review | wait for the human  |
| PR/MR has commits newer than the last review marker | review | wait for CI, review |
| Last review marker is `changes-requested`           | rework | run implementer     |
| No PR/MR and no marker                              | to do  | run implementer     |

- A change without any marker but with human comments was cut off before its first verdict. Nothing says which comments the implementer got, so it runs again. `[P]`
- A **marker** is a hidden HTML comment in every jjjunior comment, such as `<!-- jjjunior state=approved sha=abc123 round=2 seen=1767225600000 -->`. It makes the round count and the last verdict survive restarts. Only markers written by the CLI's own user count; anybody else's is plain text. `[P]`
- `seen` is the time of the newest human comment the implementer was given. Anything later is feedback, so a comment made during a run is not lost. `[P]`
- **Human feedback** is an issue comment, PR/MR comment, review summary or unresolved review comment without a marker. jjjunior posts as the user, so authorship cannot tell them apart. It counts with or without a PR/MR, so that the answer to a blocked agent restarts it. `[P]`
- Comments are read only from people with write access (GitLab developer and up; GitHub write permission or higher), never from bots. They steer an agent, so strangers on a public project must not be able to. `[P]`
- Retry and "please change this" are both just a comment. The round count restarts after human feedback. `[P]`
- If the provider board has a matching lane, the server moves the card there for visibility. It never reads the card's position as state. `[P]`

### 5.3 Loop

1. **Implement**: prepare the worktree (branch `issue-<number>`), run the implementer, require at least one commit. `[C]`
2. **Publish**: push and ensure a draft PR/MR that closes the issue and is assigned to the user. `[C]`
3. **CI**: wait for every pipeline or check on the commit. On failure, give the failed jobs' log tails to the implementer. None within 3 minutes means the repo has no CI. `[C]` A blocking manual job or a workflow awaiting approval ends with `needs-human`. `[P]`
4. **Review**: a fresh, read-only reviewer runs tests itself and returns a verdict. `[C]`
5. Rejected: post findings and go to 1 with a fresh session. Approved: post the summary and the reviewer's verification. `[C]`

`maxRounds` caps CI fixes per round and review rounds. `[C]`

The reviewer is read-only by convention and tool rules, not by a sandbox. Its changes are discarded, it takes no settings or plugins from the branch, and the server restores the clone's git config and runs its own git without hooks after every agent call. Agents are denied `git push`, `gh` and `glab`. `[P]`

Every end that needs a person posts a comment with a `needs-human` or `approved` marker: approved, agent blocked on a question, round cap, CI still failing, no commits, error or timeout. `[C]`

A running agent is aborted when the issue stops being eligible (closed, unassigned, label removed) or a client asks. `[C]`

### 5.4 Git

- One clone per repo and one worktree per issue; git operations are serialised per repo. `[C]`
- Re-runs reuse the branch and fast-forward to commits a human pushed. Uncommitted leftovers are stashed under `refs/jjjunior/leftovers/<branch>/`, before a run and before a review; diverged history fails the run. `[C]`
- A branch that was pushed and has since been deleted on the remote starts over from the default branch. So does a kept branch whose change was merged, which is force-pushed only if nothing was added to it since. `[P]`
- Clones and worktrees live in the user cache directory (`os.UserCacheDir()/jjjunior`), not in the monorepo. `[P]`

## 6. Providers `[R]`

One Go interface, one file per provider, listed in a map. Adding a provider means adding a file and a map entry; the workflow does not change.

The interface covers: list eligible issues, get repo, read issue and review comments, comment, move card (optional), find or create draft PR/MR, get CI result and failed logs.

|              | GitLab                   | GitHub              |
| ------------ | ------------------------ | ------------------- |
| Access `[P]` | `glab api`               | `gh api`            |
| Change       | merge request            | pull request        |
| CI           | pipelines and job traces | check runs and logs |
| Feedback     | unresolved discussions   | unresolved threads  |

Using the CLIs means jjjunior stores no tokens.

## 7. Harnesses `[R]`

One Go interface and a list of defined harnesses (`claude`, `opencode`).

```go
type Harness interface {
    Name() string
    Available() error // binary found on PATH
    Run(ctx context.Context, req Request, events chan<- Event) (Result, error)
}
```

- `Request`: working directory, system prompt, task prompt, result schema, read-only flag. No model: each harness uses its own default. `[R]`
- `Result`: implementer `{status: done|blocked, summary, question?}`; reviewer `{approved, findings, verification}`. The server validates it. `[C]`
- Cancelling `ctx` kills the process group. `[C]`
- The user configures the harness. If its binary is not found, the server warns, lists the defined harnesses it did find, stays up so a client can change the setting, and starts no runs. `[R]`, staying up is `[P]`
- Adapters must verify each CLI's current flags for structured output and read-only mode against its documentation before relying on them. Where a CLI has no schema option, request JSON in the prompt and validate. `[P]`

## 8. Configuration `[R]`

A gitignored `config.json` in the project root, read from the server's working directory and overridable with `--config`. `[P]` (JSON needs no dependency.) Clients read and save it through the API; the server writes it atomically and applies changes without a restart.

| Key            | Default                        | Source                                       |
| -------------- | ------------------------------ | -------------------------------------------- |
| `assignee`     | CLI's user                     | `[R]`, default `[P]`                         |
| `triggerLabel` | `claude` → proposed `jjjunior` | `[R]`, rename `[P]`                          |
| `maxRounds`    | `3`                            | `[R]`                                        |
| `parallel`     | `2`                            | `[R]`                                        |
| `timeout`      | `60m`                          | `[R]` one value for every wait: agent and CI |
| `harness`      | none                           | required to run `[R]`                        |
| `provider`     | none                           | needed to know where to look `[P]`           |
| `scope`        | none                           | GitLab group, or GitHub owner or repo `[P]`  |

Fixed, not configurable: 60 s poll interval, prompts, permission mode `auto` (Claude). `[P]`

An incomplete config is not an error: the server starts, reports what is missing and waits.

## 9. API `[P]`

HTTP with JSON over a Unix socket in the user's cache directory, readable by that user only. File permissions are the access control, so there are no tokens or origin checks. A web client later needs a TCP listener with authentication.

| Endpoint                     | Purpose                                                |
| ---------------------------- | ------------------------------------------------------ |
| `GET /status`                | warnings, missing config, available harnesses          |
| `GET /config`, `PUT /config` | read and save config                                   |
| `GET /issues`                | eligible issues with lane, round, steps and PR/MR link |
| `POST /issues/{id}/abort`    | abort the run                                          |
| `GET /events`                | server-sent events: step changes and agent output      |

Events follow the draft TUI: `step {id, issue, title, status, tokens}` and `output {step, kind, text}`. The server keeps a bounded output buffer per step and replays it to a client that connects.

## 10. TUI

Start from branch `draft/jjjunior-terminal-ui` (`apps/jjjunior/tui/`): step list grouped by issue on the left, output of the selected step on the right, follow mode, mouse and keyboard. `[R]`

The draft is a starting point, not a constraint: keep one model, one view and one API client, with two screens (runs and config). Keys are shown in the footer. `[P]`

Changes `[P]`:

- Connect to the API instead of spawning the orchestrator; quitting the TUI leaves runs going.
- Add a config screen to view and save settings, and show server warnings.
- Fix the known gap: panes do not follow window resizes inside the Nx TUI.

## 11. Development and quality

- `pnpm nx run jjjunior:preview` starts the server and the TUI together, and stops both when the TUI quits; `jjjunior:dev` runs the TUI on made-up runs. `[R]` The TUI must work under Nx's piped stdio (the draft opens the TTY itself).
- Nx targets: `dev`, `build`, `typecheck` (`go vet`), `test`, so `ci.yml` needs no project-specific edits.
- CI needs Go: add `actions/setup-go` (pinned by digest) to `.github/actions/workspace-setup`.
- 90% line coverage, enforced by the `test` target.
- Tests use fake provider and harness implementations; no network or real agents.
- Rewrite `README.md` for the new behaviour.

Done when, for both providers and both harnesses:

1. A labelled, assigned issue ends as a draft PR/MR with green CI and an approval comment.
2. A rejected review and a failed pipeline each lead to a fix round.
3. A human comment on an approved PR/MR starts rework.
4. Restarting the server mid-run neither duplicates PRs/MRs or comments nor loses the round count.
5. A missing harness produces a warning in the TUI, and it can be fixed from there.

Suggested build order: core types and lane inference with fakes; GitLab and Claude end to end; API; TUI; GitHub; OpenCode.

## 12. Open questions

Each has a working assumption so work can start.

1. **"Infer move of issue into next lane"**: does it mean section 5.2 (derive state from issue and PR/MR facts, cards are only mirrored), or that a human dragging a card should still trigger work? _Assumed: the former._
2. **Where to look**: is `provider` + `scope` in config right, or should jjjunior search every issue assigned to the user? _Assumed: config._
3. **Trigger label**: rename from `claude` now that there are two harnesses? _Assumed: `jjjunior`._
4. **Current-iteration filter**: GitHub has no direct equivalent. _Assumed: dropped._
5. **Harness per role** (for example Claude implements, OpenCode reviews)? _Assumed: one for both._
6. **Stats** (`stats.jsonl`): it is persistence, but not state. _Assumed: dropped._
7. **Unmerged `origin/pr-18`** (existing checkout via `PROJECT_DIR`, label board lists, self-signed TLS and non-standard ports, OpenCode and llama.cpp, agent log files): is any of it required? _Assumed: no; its OpenCode code is reference only._
