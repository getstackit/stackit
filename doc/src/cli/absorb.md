---
command: absorb
title: "stackit absorb – Route staged fixes to earlier commits"
description: Place small review fixes into the commits that introduced the affected lines. Preview how Stackit assigns each staged hunk.
---

# stackit absorb

Place small review fixes into the commits that introduced the affected lines. Preview how Stackit assigns each staged hunk.

```bash
git add -p
stackit absorb --dry-run
stackit absorb
```

Inspect `git diff --cached` afterwards. Ambiguous hunks can remain staged and may need a targeted `stackit modify`.

[Related guide](/workflows/daily.md) · [Global flags](/cli/reference.md#global-flags) · [All commands](/cli/reference.md)
