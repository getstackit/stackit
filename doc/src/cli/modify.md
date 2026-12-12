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
