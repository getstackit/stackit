---
icon: material/robot
title: Use Claude Code and Codex with stacked PRs
description: AI-assisted stacking with Claude Code and Codex. Intelligent skills for creating branches, syncing stacks, absorbing changes, and fixing issues.
---

# Use Claude Code and Codex with Stackit

Give your agent the Stackit workflow so it can plan reviewable branches,
run checks, and preview GitHub changes. Use [separate worktrees](../worktrees/agents.md)
when agents are working on independent features.

## Setup

Run `stackit agent install` to choose the agent formats interactively.
To install both skill formats in your home directory, run

```bash
stackit agent install --format=claude,codex
```

| Agent | Main skill directory |
| --- | --- |
| Claude Code | `~/.claude/skills/stackit/` |
| Codex | `~/.codex/skills/stackit/` |

In a Git repository, the installer can also offer to add project guidance
to `CLAUDE.md` or `AGENTS.md`. Review that change with your team. Open a
new agent session after installing the skills.

## Plan a stack

Ask the agent to propose a structure before it starts committing. For example,

> Separate the cart endpoint and its UI into two stacked branches. Keep
> tests with the corresponding change. Tell me which checks you will run
> and stop before publishing.

Check the plan against the actual dependency. If the UI doesn't require an
API change, the two tasks may belong in separate stacks.

## Verify the result in your terminal

```bash
git status --short
stackit tree
stackit submit --stack --dry-run
```

Check that the endpoint targets trunk and the UI targets the endpoint.
Review the diff on each branch and rerun any tests that need local services.
Use [the submission guide](../start/submit.md) when ready to publish.

## Address feedback

For feedback on an earlier layer, ask the agent to stage just the relevant
files and amend the branch with $$stackit modify$$. For fixes spanning
several layers, ask it to run `stackit absorb --dry-run` and explain the
proposed assignments. Check what remains staged after applying the plan.

[Review workflow](../workflows/daily.md) · [Resolve conflicts](../workflows/restack.md)
