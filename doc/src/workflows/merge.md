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

Check the target branch, approvals and required checks. These workflows use
GitHub automerge. Confirm your repository allows it and that you have permission
to merge. Resolve failing checks before proceeding.

## Choose one merge strategy

=== "One PR"

    `stackit merge next --wait` enables automerge for the bottom PR, waits
    for it to land, then updates trunk and restacks the remaining branches.
    Use this when the API is approved but the UI is still under review.

    Without `--wait`, `stackit merge next` returns after enabling automerge.
    Run `stackit sync --restack` after GitHub merges the PR.

=== "In order"

    `stackit merge drain --dry-run` previews the sequence. When each layer
    can land independently, run `stackit merge drain` to wait for each merge
    and restack the remaining PRs before proceeding. Add `--count 2` to
    stop after the first two merges.

=== "Together"

    `stackit merge ship --dry-run` previews consolidation. Run
    `stackit merge ship` to open a new PR containing the stack and enable
    automerge. Check the new PR's required reviews and CI. The combined
    change reaches trunk in one merge.

## Verify what remains

Run `stackit tree` and check GitHub. For a partially merged stack, review
the remaining diff and run `stackit submit --stack --dry-run` before
updating dependent PRs. If the next branch conflicts with trunk,
[resolve the restack](restack.md#resolve-a-conflict).
