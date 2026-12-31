---
command: modify
title: "stackit modify – Amend a branch and restack"
description: Update the current commit and rebase dependent branches automatically. Use a new commit when you want to preserve the original one.
---

# stackit modify

Update the current commit and rebase dependent branches automatically. Use a new commit when you want to preserve the original one.

```bash
git add api.txt
stackit modify
stackit submit --stack --dry-run
```

A local restack doesn't update GitHub. Include `--stack` to publish the rebased descendants too.

[Related guide](/workflows/daily.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)

## Preview the effect on a stack

Run `stackit impact [branch]` to list affected branches, locally recorded open
PRs and dependent worktrees. To test a specific change, stage it first or
pass the same staging flags you intend to use.

```bash
stackit modify --dry-run
stackit modify -a --into api-types --dry-run --json
stackit move --onto main --dry-run
stackit fold --dry-run
stackit squash --dry-run
stackit reorder --order api,client,tests --dry-run
```

Each preview accepts `--json`. Supply reorder branches from bottom to tip.
A dry run uses a temporary index and object directory. It applies linear
changes one commit at a time using Git's merge machinery. A conflict blocks
predictions for descendants. Unsupported histories or Git versions can give
`unknown`. Predictions assume the same input files and branch tips and cannot
account for future edits, hooks or manual resolutions.

Branches in dependent worktrees show the effect of a **later** restack.
The edit leaves those checkouts under their own owners' control.
