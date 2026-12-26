---
title: Tales from the Monorepo
description: A reflecton on how my approach to monorepo strategies has shifted in the the last two years, influenced by professional and private projects alike.
date: 2027-01-01
status: Draft
---

During my [Two Years at HERO Software](http://localhost:4321/writing/two-years-at-hero-software/), I collaborated with the Staff Engineering team on the developer workspace of the core product, devising solutions to meet then current and future needs.

One of the solutions devised aimed to unify the growing multi-repo workspace by centralising and improving code and tool sharing through a monorepo across established engineering teams.

This post won't cover the details of HERO Software's core product workspace but will take a look at how my approach to monorepo architecture has been shaped and evolved since then.

## To share or not to share

A monorepo is not a universal solution to issues with source control strategies. As with any other decision, it should be considered alongside a variety of factors and options before committing to migration.

Sharing one repository is best suited for **projects that share and change together**. These projects are identifiable by their frequently updated code contracts and reliance on highly homogeneous toolchains.

Conversely, not every project is suited to a monorepo if it cannot benefit from the aforementioned environment or the target lacks facilities to scale, which we'll explore in [One pipeline to rule them all](#one-pipeline-to-rule-them-all).

## Where I place what

- What belongs in apps, and when something earns a place in packages
- Which configs live at the root or within a project, and why

```txt
├─ apps/
│  ├─ backend
│  └─ frontend
├─ packages/
├─ eslint.config.ts/
```

## One pipeline to rule them all

- Why affected runs on pull requests and run-many on main
- What caching saves locally and in CI, and why that is enough without Nx Cloud

## Exceptions to the rule

- Why app-specific automation, such as the Open Graph images, gets its own workflow
- How bots push to main without triggering loops or racing each other

## What I would do differently

- What still causes friction
- When I would choose separate repositories instead

---

## Context

My monorepo is home to three rather different projects: this website, a design system primer and **jjjunior**, a small tool that runs local coding agents for cards on a GitLab board. What they share is a single toolchain, and the aim of keeping it boring enough that adding another project costs very little.

### Foundation

[pnpm](https://pnpm.io/) workspaces manage the packages, with a catalog to keep shared dependency versions in one place. [Nx](https://nx.dev/) sits on top and runs the tasks. It caches their results locally and, on pull requests, only runs what is affected by a change. I deliberately leave Nx Cloud disabled.

### Projects

| Project              | Built with                                  | Tested with             |
| -------------------- | ------------------------------------------- | ----------------------- |
| jairusjoer.com       | Astro, React, MDX, Tailwind CSS             | Playwright and axe-core |
| design-system-primer | Astro, Starlight, StyleX, Style Dictionary  | Node's test runner      |
| jjjunior             | TypeScript run directly by Node, and Effect | Node's test runner      |

The tests follow what each project needs. The website is checked for accessibility in a real browser, while the other two enforce 90% line coverage, on the token formatter and the agent tooling respectively.

### Guardrails

[ESLint](https://eslint.org/) and [Prettier](https://prettier.io/) are configured once at the root and cover the whole repository, from TypeScript and Astro to CSS, JSON and Markdown. [Husky](https://typicode.github.io/husky/) runs both against staged files before each commit.

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/) with a mandatory scope. The list of allowed scopes is derived from the project folders, so a new project is picked up without touching the configuration.

### Automation

A single [GitHub Actions](https://github.com/features/actions) workflow verifies every change, with one job per tool rather than one per project. Projects opt in by providing an Nx target, such as `build` or `test`, so the workflow never needs to know their names. Anything it runs, I can run on my own machine with the same command.

Releases are cut weekly with `nx release`, but only if CI is green. It derives the version and changelog from the commit history, which is where the commit convention pays off. [Renovate](https://docs.renovatebot.com/) takes care of dependency updates, grouping minor and patch releases and waiting three days before adopting anything new.

### Agents

The repository is also set up to be worked on by coding agents. An `AGENTS.md` file documents the conventions, and Nx contributes agent skills and an MCP server, so that an agent can explore the workspace instead of guessing at it.
