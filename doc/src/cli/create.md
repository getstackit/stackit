---
command: create
title: "stackit create – Create a stacked Git branch"
description: Start a new branch from your current checkout and commit just the staged changes. The previous branch becomes its parent.
---

# stackit create

Start a new branch from your current checkout and commit just the staged changes. The previous branch becomes its parent.

```bash
git add api.txt
stackit create cart-api -m "Add cart API"
stackit tree
```

Check `git diff --cached` first. On a clean checkout, create can make an empty branch.

[Related guide](/start/stack.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
