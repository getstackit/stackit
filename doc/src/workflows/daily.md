---
icon: material/clock-outline
title: Update stacked PRs after code review
description: Common daily tasks with stackit including updating after code review, using absorb for multi-branch fixes, and syncing with main.
---

# Update stacked PRs after code review

Common tasks you'll perform regularly when working with stacked changes.

## Updating After Code Review

Suppose a reviewer asks for a new endpoint on `cart-api` while you're
working on `cart-ui`. Continue from the [local tutorial](../start/index.md).
Move down one branch, edit the API, and stage the change.

```bash
stackit down
echo 'GET /cart/items' >> api.txt
git add api.txt
stackit modify
```

Stackit amends `cart-api` and automatically rebases `cart-ui` onto it.
If that stops at a conflict, [resolve it before continuing](../guide/troubleshooting.md#merge-conflicts-during-restack).

```bash
stackit tree
stackit submit --stack --dry-run
```

You should see two added lines on `cart-api` and one on `cart-ui`.
You're still on the API branch, so `--stack` includes the updated UI branch too.
In a GitHub repository, [submit both PRs](../start/submit.md) with `stackit submit --stack`.
The tutorial repository is local, so stop at the preview.

<figure>
  <video controls muted playsinline preload="none" width="800" style="max-width:100%" aria-label="Amend the API branch and watch Stackit restack the UI branch."
    poster="../../assets/demos/review.png" src="../../assets/demos/review.mp4"></video>
  <figcaption>Amend the API branch and watch Stackit restack the UI branch.</figcaption>
</figure>

## Using Absorb for Multi-Branch Fixes

$$stackit absorb$$ is like magic for stacked PRs. If you have small fixes for multiple branches in your stack, just stage them all and run absorb.

Example scenario: You notice a typo in `add-api` and a bug in `add-logic`:

```bash
# Make fixes to multiple files
git add internal/api.go internal/logic.go

# Intelligently amend to the correct branches
stackit absorb
```

Stackit figures out which changes belong to which branch and amends them automatically.

## Syncing with the Main Branch

To keep your stack up-to-date with `main`:

```bash
stackit sync --restack
```

This command:

1. Pulls the latest changes from `main`
2. Deletes branches that have already been merged
3. Restacks your remaining branches on top of the new `main`

!!! tip
    [Preview cleanup and resolve conflicts](restack.md) before updating GitHub.

## Flattening a Stack

After landing PRs from the middle of a stack, use $$stackit flatten$$ to move branches closer to trunk:

```bash
stackit flatten
```

This analyzes each branch and tests whether it can be rebased directly onto trunk (or closer to it). Branches that depend on changes from their parent will stay in place.

### Before Flattening

```
● feature-c
│
◯ feature-b (merged)
│
◯ feature-a (merged)
│
main
```

### After Flattening

```
● feature-c
│
main
```

## Working on Multiple Stacks

To work on separate features simultaneously, each in their own directory:

```bash
# Create a new stack with its own worktree
stackit create my-feature -m "feat: start new feature" -w
```

This creates:

- A new branch `my-feature` tracked by stackit
- A worktree at `../your-repo-stacks/my-feature/`

Navigate to the worktree:

```bash
# With shell integration: auto-changes directory
stackit worktree open my-feature

# Without shell integration: use command substitution
cd $(stackit worktree open my-feature)
```

See the [Worktrees Guide](../worktrees/index.md) for comprehensive documentation.

## Next Steps

- [Advanced Workflows →](advanced.md)
- [Team Collaboration →](collaboration.md)
- [Worktrees →](../worktrees/index.md)
