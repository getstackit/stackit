---
title: Stackit vs GitHub CLI stacks
description: Compare gh stack and Stackit for linear pull requests, branching work, cascading rebases and native GitHub stack metadata.
---

# Stackit vs GitHub CLI stacks

GitHub's `gh stack` extension and Stackit both support dependent pull
requests. The easiest way to choose is to draw the branches you need.

## One sequence of changes

For `main → cart-api → cart-ui`, either tool can support a linear review.
GitHub documents the extension in its [creation guide](https://docs.github.com/en/pull-requests/how-tos/create-pull-requests/creating-stacked-pull-requests)
and [guide to managing stacks](https://docs.github.com/en/pull-requests/how-tos/create-pull-requests/managing-stacked-pull-requests).

| Task | GitHub CLI extension | Stackit |
| --- | --- | --- |
| Start the stack | `gh stack init cart-api` | `stackit init` then `stackit create cart-api` |
| Add the next branch | `gh stack add cart-ui` | `stackit create cart-ui` |
| Rebase descendants | `gh stack rebase --upstack` | `stackit restack --upstack` |
| Submit the stack | `gh stack submit` | `stackit submit --stack` |

For Stackit, stage each change before `create`. If you want the GitHub
stack panel, [configure native stack synchronization](../integrations/github-stacks.md)
before submitting. You can preview submissions with `--dry-run`.

## Several children share a parent

Suppose both a browser UI and a mobile client need the API, but they don't
depend on each other. In Stackit's default tree mode, create the first
child, check out `cart-api` again, then create the second child. Both PRs
target the API and can proceed independently.

GitHub represents a native stack as an ordered chain. Keep branching work as
ordinary related PRs or choose a linear dependency order if a single native
stack is important. [Try the local tutorial](../start/index.md) before
[moving existing branches](../start/migrate.md).
