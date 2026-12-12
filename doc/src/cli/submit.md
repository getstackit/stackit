---
command: submit
title: "stackit submit – Publish stacked pull requests"
description: Push Git branches and open or update one GitHub PR per branch. Preview the selected branches before updating an existing review.
---

# stackit submit

Push Git branches and open or update one GitHub PR per branch. Preview the selected branches before updating an existing review.

```bash
stackit submit --stack --dry-run
stackit submit --stack --draft
```

From the middle of a stack, plain `submit` excludes descendants. Use `--stack` to include them. Draft mode applies to new PRs.

[Related guide](/start/submit.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
