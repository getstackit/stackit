---
command: merge
title: "stackit merge – Merge a stack of pull requests"
description: Check which PR can land next, merge a stack in order or consolidate several changes into a single PR.
---

# stackit merge

Check which PR can land next, merge a stack in order or consolidate several changes into a single PR.

```bash
stackit merge status
stackit merge next --dry-run
```

Use `merge status --all` to browse the team's stacks, `--no-interactive` for
a text snapshot or `--json` for scripts. In the terminal, press `r` to refresh
and `q` to quit.

`merge next` returns after enabling auto-merge. Add `--wait` to wait for the merge and restack the remaining branches.

[Check readiness and choose a merge strategy](/workflows/merge.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
