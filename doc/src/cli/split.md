---
command: split
title: "stackit split – Split a branch into smaller PRs"
description: Extract files, hunks or commits into separate Git branches. Preview a split before rewriting the original branch.
---

# stackit split

Extract files, hunks or commits into separate Git branches. Preview a split before rewriting the original branch.

```bash
stackit split --by-file api.txt --dry-run
```

By default the new branch goes below the current branch for a file split. Use `--above` if it depends on the original branch.

[Related guide](/workflows/advanced.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
