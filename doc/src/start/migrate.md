---
title: Migrate existing Git branches to Stackit
description: Adopt Stackit for an existing feature or series of GitHub pull requests. Record each parent locally, inspect the stack and preview submission.
---

# Track existing branches with Stackit

You can try Stackit on one feature while the rest of the team keeps its
current workflow. Start from a clean checkout with local copies of the
branches. Finish pending rebases in your previous tool first.

## Check the intended bases

Suppose `cart-api` targets `main` and `cart-ui` targets `cart-api`.
Compare that plan with the PR bases on GitHub and inspect the branch diffs.

```bash
git status --short
git diff --stat main...cart-api
git diff --stat cart-api...cart-ui
```

If the UI diff includes unrelated API changes, check the history and
coordinate with the author before changing any bases. For a teammate's
existing Stackit stack, [fetch it by PR number](../workflows/collaboration.md#getting-stacks-from-teammates)
instead of entering the parents manually.

## Track from the bottom up

```bash
stackit init --trunk main --no-interactive
stackit track cart-api --parent main
stackit track cart-ui --parent cart-api
stackit checkout cart-ui
stackit tree
```

Tracking records relationships in the local repository. It doesn't open PRs.
Check that `cart-ui` is above `cart-api`, then run `stackit parent` to
confirm the immediate base. For a single existing branch, only the first
`track` command is needed.

## Check before switching tools

```bash
stackit submit --stack --dry-run
```

Check whether Stackit proposes to create or update each PR. If it plans a
new PR for an existing branch, stop and check the remote, branch names and
GitHub authentication. If the tree requests a restack, [review the rebase
workflow](../workflows/restack.md) before publishing.

Coordinate who will push the next revision. Avoid letting two tools rewrite
the same stack between reviews.

- [Map Graphite commands to Stackit](../guide/graphite.md)
- [Compare GitHub CLI stacks and Stackit](../guide/github-cli.md)
