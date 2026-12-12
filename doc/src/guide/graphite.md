---
title: Stackit vs Graphite CLI for stacked pull requests
description: Compare everyday Graphite and Stackit commands for creating branches, amending commits and submitting PRs. Try a migration on a single feature.
---

# Stackit vs Graphite CLI

If your team uses Graphite's review interface, first decide where reviewers
will spend their time. Graphite's [quickstart](https://graphite.com/docs/intro-to-graphite)
takes reviewers to its web app. Stackit submits to GitHub directly, where
teammates can review the PRs using the normal GitHub workflow.

## Translate your daily commands

| Goal | Graphite CLI | Stackit |
| --- | --- | --- |
| Start a branch with staged work | `gt create` | [`stackit create`](../cli/create.md) |
| Amend the current change | `gt modify` | [`stackit modify`](../cli/modify.md) |
| Update dependent branches | `gt restack` | [`stackit restack`](../cli/restack.md) |
| Submit through the current branch | `gt submit` | [`stackit submit`](../cli/submit.md) |
| Include branches above it | `gt submit --stack` | `stackit submit --stack` |
| Update from trunk | `gt sync` | [`stackit sync --restack`](../cli/sync.md) |

These are equivalent goals. Check the [Graphite command reference](https://graphite.com/docs/command-reference)
before transferring scripts because prompts and flags vary.

## Test a handoff

Start with a stack of two existing PRs. Note their numbers, base branches
and the expected diff of the upper PR. [Track the branches](../start/migrate.md)
in Stackit and compare that information to the local tree and submission preview.

If the review team needs GitHub's stack panel, [enable native stacks](../integrations/github-stacks.md)
for a linear chain. If two independent child PRs share the same parent,
keep Stackit's default tree mode and review the linked PRs individually.
