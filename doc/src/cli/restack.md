---
command: restack
title: "stackit restack – Rebase dependent Git branches"
description: Replay branch commits on their current parents after a rebase or a change in branch ancestry. Limit the operation to the branches you want to update.
---

# stackit restack

Replay branch commits on their current parents after a rebase or a change in branch ancestry. Limit the operation to the branches you want to update.

```bash
stackit tree
stackit restack --upstack
```

Resolve conflicts and stage the affected files before `stackit continue`. Run `stackit abort` to cancel an interrupted restack.

[Related guide](/guide/troubleshooting.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
