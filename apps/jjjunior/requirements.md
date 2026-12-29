# Requirements

## Harnesses

- Allows future harnesses to be simply added
- Should support OpenCode and Claude from the start
- Uses default model of harness (not configurable yet)

## Git Providers

- Should support GitLab and Github from the start
- Allows future providers to be simply added

## Architecture

- Expects configured harness by user, warns if not found based on list of defined harnesses
- Server is headless and thus can be steered via TUI, GUI, Web frontend, etc.
- Separate server into server/ directory, tui from draft/jjjunior-terminal ui in tui/ directory
- preview command starts both server and provided tui; dev runs the tui on a mock server
- use Go instead of Typescript for the server
- Keep configuration surface minimal at start, assume sane defaults wherever possible
- Configurable:
  - Assignee
  - Trigger Label
  - Max rounds
  - Parallel
  - Timeout (same for all, agent, waiting on ci, etc.)
- Instead of env file, use something like json, yaml, etc.
  - clients can update and save these values through tui, gui, etc.

## Status

- No persistence (e.g. db) on server, infer from issue/pr context
- Infer move of issue into next lane instead of relying on work item statuses
