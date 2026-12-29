<!-- nx configuration start-->
<!-- Leave the start & end comments to automatically receive updates. -->

# General Guidelines for working with Nx

- For navigating/exploring the workspace, invoke the `nx-workspace` skill first - it has patterns for querying projects, targets, and dependencies
- When running tasks (for example build, lint, test, e2e, etc.), always prefer running the task through `nx` (i.e. `nx run`, `nx run-many`, `nx affected`) instead of using the underlying tooling directly
- Prefix nx commands with the workspace's package manager (e.g., `pnpm nx build`, `npm exec nx test`) - avoids using globally installed CLI
- You have access to the Nx MCP server and its tools, use them to help the user
- For Nx plugin best practices, check `node_modules/@nx/<plugin>/PLUGIN.md`. Not all plugins have this file - proceed without it if unavailable.
- NEVER guess CLI flags - always check nx_docs or `--help` first when unsure

## Scaffolding & Generators

- For scaffolding tasks (creating apps, libs, project structure, setup), ALWAYS invoke the `nx-generate` skill FIRST before exploring or calling MCP tools

## When to use nx_docs

- USE for: advanced config options, unfamiliar flags, migration guides, plugin configuration, edge cases
- DON'T USE for: basic generator syntax (`nx g @nx/react:app`), standard commands, things you already know
- The `nx-generate` skill handles generator discovery internally - don't call nx_docs just to look up generator syntax

<!-- nx configuration end-->

## CI Conventions (GitHub Actions)

How to handle CI files for apps in this monorepo:

- **One generic CI workflow, one job per tool.** `.github/workflows/ci.yml` is the only PR/push verification workflow. It runs an `nx` matrix job in parallel with one entry per Nx target (`format`, `lint:eslint`, `lint:commits`, `typecheck`, `build`), then a `test` job (`needs: nx`, so it replays the build from the Nx cache instead of building again), and a `platforms` job repeats the `test:platforms` target on macOS and Windows for projects that ship native programs (it must run without a Unix shell of its own, so put logic in a Node script). Each job runs `pnpm exec nx $NX_SCOPE -t <target> -c check`; `-c check` makes tools read-only, so there is no post-run `git diff`. Checkout is shallow except where history is needed (pull requests for `nx affected`, and `lint:commits`). `NX_SCOPE` is `affected` on pull requests (with `nrwl/nx-set-shas`, pinned by digest like every action; Renovate maintains the pins) and `run-many` on pushes to main. Job names are static (the target name) so they can be registered as required status checks. Workspace-level tools (root prettier/eslint/tsc) are targets of the root `workspace` project (`project.json`; `package.json` sets `nx.includedScripts: []`), whose inputs cover the whole repo, so they stay unconditional. A new tool needs an Nx target (with a `check` configuration when its default mode writes files) and one matrix entry; a new app needs zero edits to `ci.yml`. Nothing may hardcode project names or app paths. Every job sets `timeout-minutes` so hung runs can't burn the 6-hour default.
- **Apps opt into CI through Nx targets.** Standard target names consumed by `ci.yml`: `typecheck`, `build`, `test` (apps whose types are generated, like Astro, provide `sync`, which the root `lint:eslint` depends on because type-aware rules need them on a fresh checkout; Playwright projects also provide `install-browsers` and `install-deps`, the latter for cache hits where only system packages are missing; the `test` job installs browsers). If CI needs to do anything to an app, it must be reproducible locally as `pnpm nx run <project>:<target>` — put the logic in an app target, package script, or script file inside the app (see `apps/jairusjoer.com/actions/open-graph.sh`).
- **Shared setup is a composite action.** Every workflow job runs `actions/checkout` first, then `./.github/actions/workspace-setup` (pnpm + Node + Go + frozen install). Don't repeat those steps inline. The checkout can't live inside the composite action: GitHub resolves local `uses: ./...` actions from the runner workspace, which is empty until the repository is checked out.
- **App-owned automation gets its own file**, named `<app-slug>-<concern>.yml` where `<app-slug>` is the Nx project name in lowercase with non-alphanumeric runs collapsed to `-` (e.g. `jairusjoer-com-open-graph.yml`). Deploy/generation/publishing pipelines live there, never in `ci.yml`. Such a workflow may reference its own project by name (unlike `ci.yml`).
- **Triggers stay narrow.** App workflows use `paths:` filters covering the app directory, its inputs (e.g. scripts/actions), and the workflow file itself, plus `workflow_dispatch` for manual runs. Commit-pushing workflows must guard against self-triggering: end bot commit messages with `[skip ci]` (GitHub skips workflows for such pushes) and keep a `contains(head_commit.message, '[skip ci]')` `if:` guard as defense-in-depth for multi-commit pushes (see `jairusjoer-com-open-graph.yml`).
- **Caching:** Nx's local task cache covers task outputs via `targetDefaults` in `nx.json` (`build` and `typecheck` are cacheable, as are the root `format` and `lint:eslint` targets in `project.json`; `open-graph` and the app `test` target depend on `build`; Nx Cloud stays disabled via `neverConnectToCloud`); `ci.yml` restores `.nx/cache` via `actions/cache` (safe across branches — the cache is content-addressed by task inputs); `workspace-setup` caches the pnpm store through `actions/setup-node` (install always runs, so postinstall and native builds stay correct), and Actions caches also hold tool binaries such as Playwright browsers (install skipped on a hit, system dependencies installed separately), keyed on the resolved Playwright version.
- **Artifacts and secrets:** failure artifacts use workspace-wide globs (e.g. `apps/**/playwright-report`), not per-project paths. Secrets are named with the uppercased app slug prefix, e.g. `JAIRUSJOER_COM_*`.
- **Coverage:** `jjjunior` enforces 90% statement coverage through `go test`; `jairusjoer.com` is covered by Playwright accessibility tests and `design-system-primer` enforces 90% line coverage on its token formatter through `node --test`.
- **Branch writers:** `release.yml` and the open-graph workflow push to `main` with `GITHUB_TOKEN`; if branch protection is enabled, the github-actions bot needs a bypass for them.
- **Housekeeping:** every workflow declares least-privilege `permissions` and a `concurrency` group named after the workflow file (workflows that push to the same branch, `release.yml` and the open-graph workflow, share `repo-writes-<ref>` so they can't race); workflows using `nx affected` must check out with `fetch-depth: 0` and run `nrwl/nx-set-shas` (pinned by digest, like every action).
