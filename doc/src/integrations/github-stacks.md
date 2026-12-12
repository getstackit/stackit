---
title: Use native GitHub stacked pull requests with Stackit
description: Link a linear chain of GitHub PRs with Stackit. Enable automatic stack metadata sync or request it once, then diagnose skipped stacks.
---

# Show a Stackit stack in GitHub

A normal Stackit submission sets each pull request's base to its parent.
GitHub can also display an ordered stack with its own navigation. To request
that view from Stackit, use a linear chain of at least two PRs in the same
repository. See [GitHub's requirements](https://docs.github.com/en/pull-requests/reference/stacked-pull-requests).

## Enable the integration

Check the current tree before changing your repository settings. Linear mode
allows independent stacks from trunk, but prevents new forks above trunk.
Changing the setting won't rearrange existing branches.

```bash
stackit tree
stackit config set stack.shape linear
stackit config set github.stack true
stackit submit --stack --dry-run
```

When the planned changes look right, run `stackit submit --stack`.
Stackit attempts to reconcile native stack metadata for eligible chains.
Open one of the PRs and check the order in GitHub. In the cart example,
`cart-api` targets `main` and `cart-ui` targets `cart-api`.

## Request a single sync

With `stack.shape` set to `linear`, you can request synchronization without
turning on `github.stack` permanently.

```bash
stackit submit --stack --with-native-stack
```

This command publishes changes. The explicit flag reports a failure if
synchronization fails. Check GitHub before retrying because the branch
pushes or PR updates may already have succeeded.

## If the stack panel is missing

- Check that you submitted at least two PRs together. Use `--stack` from the middle.
- Check for forks with `stackit tree`. Two sibling PRs don't form a linear chain.
- Read the submission summary. Configured synchronization is best effort,
  so ordinary PR submission can succeed if the Stacks API is unavailable.
- For scripted submits, inspect `github_stacks` and `github_stack_skips` in
  `--json` output for each chain.

[GitHub Actions checks](github.md) handle locks and merge order separately.
See [Stackit vs GitHub CLI stacks](../guide/github-cli.md) for local command differences.
