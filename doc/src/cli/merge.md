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

`merge next` returns after enabling automerge. Add `--wait` to wait for the merge and restack the remaining branches.

[Related guide](/start/submit.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
