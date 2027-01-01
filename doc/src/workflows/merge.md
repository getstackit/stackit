---
title: How to merge stacked pull requests on GitHub
description: Compare merging one PR, draining a stack in order and consolidating a stack. Preview the plan and verify which branches remain.
---

# Merge stacked pull requests on GitHub

In a stack of `cart-api` and `cart-ui`, the UI targets the API branch.
Merging the base PR first lets reviewers check the UI again against trunk.
If both changes must ship together, you can consolidate them.

## Check readiness

```bash
stackit tree full
stackit merge status
stackit merge next --dry-run
```

`stackit merge status` groups open GitHub PRs by their base branches, even
when you haven't checked them out. You see the whole stack if it contains
one of your PRs or an unpublished local branch. Use `--all` for the team.

In a terminal, select a PR with ↑/↓ or `j`/`k` to see its base, checks,
unresolved threads and URL. Press `r` to refresh and `q` to quit. Stackit
shows suggested commands for you to run separately.

**Ready** means GitHub reports the PR can merge into its current base.
A ready `cart-api` can still have a blocked `cart-ui`. The suggested drain
count estimates how many PRs could land in order from trunk. GitHub may
run checks again when the UI starts targeting trunk.

Use `--no-interactive` for a text snapshot or `--json` for scripts.
If GitHub is unavailable, Stackit warns and shows only local stacks.
Cached PRs have unknown readiness.

To request auto-merge when publishing a PR, see
[auto-merge on submit](../start/submit.md#request-auto-merge).

## Choose one merge strategy

=== "One PR"

    `stackit merge next --wait` requests auto-merge for the bottom PR, waits
    for it to land, then updates trunk and restacks the remaining branches.
    Use this when the API is approved but the UI is still under review.

    Without `--wait`, `stackit merge next` returns after enabling auto-merge.
    Run `stackit sync --restack` after GitHub merges the PR.

=== "In order"

    `stackit merge drain --dry-run` previews the sequence. When each layer
    can land independently, run `stackit merge drain` to wait for each merge
    and restack the remaining PRs before proceeding. Add `--count 2` to
    stop after the first two merges.

=== "Together"

    `stackit merge ship --dry-run` previews consolidation. Run
    `stackit merge ship` to open a new PR containing the stack and enable
    auto-merge. Check the new PR's required reviews and CI. The combined
    change reaches trunk in one merge.

If the repository disables auto-merge or the PR belongs to a
[native GitHub Stack](../integrations/github-stacks.md), `merge next --wait`
and `merge drain` can wait for GitHub to report the PR as mergeable and
then merge it directly. Without `--wait`, `merge next` stops if it can't
enable auto-merge.

## Verify what remains

Run `stackit tree` and check GitHub. For a partially merged stack, review
the remaining diff and run `stackit submit --stack --dry-run` before
updating dependent PRs. If the next branch conflicts with trunk,
[resolve the restack](restack.md#resolve-a-conflict).
