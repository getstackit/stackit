---
title: How to rebase a stack of Git branches
description: Sync with main, rebase dependent branches in order, resolve conflicts and preview updated GitHub PRs with Stackit.
---

# Rebase a stack of Git branches

Suppose `cart-ui` depends on `cart-api` and someone has merged a change into
`main`. Rebasing only the UI would leave the API branch behind. Stackit uses
the recorded parent of each branch to replay the API first and the UI second.

## Choose the starting point

| What changed? | What to run |
| --- | --- |
| The remote trunk advanced | `stackit sync --restack` |
| You rebased a local parent yourself | From that parent, `stackit restack --upstack` |
| You used `stackit modify` | Check the result with `stackit tree`. Modify already restacks descendants. |
| Several independent stacks need updating | `stackit restack --all-stacks` against local trunk |

## Update from GitHub

Save your edits first. Check the remote and the branches Stackit proposes to
clean up, especially if someone else merged the API PR.

```bash
git status --short
stackit tree
stackit sync --dry-run
```

If the preview matches your expectations, run `stackit sync --restack`.
Plain `sync` restacks branches that need a new parent. The flag includes
the rest of the current stack too. Check for skipped branches in dirty worktrees.

## Resolve a conflict

If the API change conflicts, inspect `git status`. Edit each conflicted file to
keep the intended behavior from both branches, then stage only the resolved files.

```bash
git add api.txt
stackit continue
```

The UI branch may need a separate resolution. To abandon an interrupted operation
use `stackit abort`. If an operation already finished, see
[recovering from a failed operation](../guide/troubleshooting.md#recovering-from-a-failed-operation).

## Verify the result

```bash
stackit tree
stackit submit --stack --dry-run
```

If both PRs remain open, the UI should still target the API. If the API has
landed, look for the UI directly above `main`. Run your tests and
[update the PRs](../start/submit.md) once the bases look right.
