---
command: worktree create
title: "stackit worktree create – Start a stack in a new directory"
description: Start a worktree from trunk or the committed tip of a tracked branch and keep your original checkout available.
---

# stackit worktree create

Start from trunk by default. To [build on another branch](/worktrees/getting-started.md#build-on-another-branch),
use `--from` with a local branch tracked by Stackit.

```bash
stackit worktree create payments --no-open
stackit worktree create frontend --from cart-api
stackit worktree list --tree
```

The anchor holds the stack. Open the worktree and create your first review branch there. Use `worktree attach` for an existing stack.

[Related guide](/worktrees/getting-started.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
