---
command: worktree
title: "stackit worktree – Manage isolated Git checkouts"
description: Keep multiple stacks open in separate directories. List existing worktrees and inspect cleanup candidates without removing files.
---

# stackit worktree

Keep multiple stacks open in separate directories. List existing worktrees and inspect cleanup candidates without removing files.

```bash
stackit worktree list
stackit worktree prune --dry-run
```

Copy any ignored files you want to keep before removing a directory. Git cannot restore them.

[Related guide](/worktrees/management.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
