---
command: sync
title: "stackit sync – Sync branches with the remote"
description: Update trunk, reconcile landed PRs and restack affected branches. Preview local cleanup before accepting changes.
---

# stackit sync

Update trunk, reconcile landed PRs and restack affected branches. Preview local cleanup before accepting changes.

```bash
stackit sync --dry-run
stackit sync --restack
stackit sync --dry-run --restack --all-stacks --json
```

Check for local commits on trunk first. Use `--restack` to rebase the entire current stack, including branches whose parent stayed the same.

Use `--restack --all-stacks` to include every stack on this trunk in a preview or live sync. Use `--no-restack` to skip restacking. Passing both `--restack` and `--no-restack` is an error.

[Related guide](/workflows/daily.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
