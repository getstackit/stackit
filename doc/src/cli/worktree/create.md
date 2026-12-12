---
command: worktree create
title: "stackit worktree create – Start a stack in a new directory"
description: Create an independent worktree with an anchor branch based on trunk and keep your original checkout available.
---

# stackit worktree create

Create an independent worktree with an anchor branch based on trunk and keep your original checkout available.

```bash
stackit worktree create payments --no-open
stackit worktree list
```

The anchor holds the stack. Open the worktree and create your first review branch there. Use `worktree attach` for an existing stack.

[Related guide](/worktrees/getting-started.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
