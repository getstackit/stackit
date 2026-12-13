---
command: absorb
title: "stackit absorb – Route staged fixes to earlier commits"
description: Address feedback on several PRs from the tip of your stack. Preview destinations, assign new files, and keep unrelated work local.
---

# stackit absorb

Stay on the tip while you address feedback on several PRs. For example, on a
stack of `auth → api → ui`, edit the authentication policy and API routes while
`ui` is checked out. Stage the fixes and any new tests you want to include.

```bash
git add policy.txt routes.txt policy.test
stackit absorb --dry-run
stackit absorb
```

Stackit matches each edit to the nearest commit that changed those lines.
When a staged text file is new or an edit has no clear destination, Stackit
opens the review screen. Use `stackit absorb --review` to inspect every
suggestion even when all edits matched.

| Key | Action |
| --- | --- |
| ↑ / ↓ | Select an edit and see its diff |
| ← / → | Cycle through eligible branch tips, the suggested commit and **Leave staged** |
| Space | Toggle between the selected destination and **Leave staged** |
| Page Up / Page Down | Scroll through a long diff |
| Enter | Continue to the plan and confirmation |
| Esc | Cancel before rewriting history |

To send all staged text edits and new text files to the latest commit on
`auth`, use `stackit absorb --into auth`. The target must be the current
branch or a modifiable ancestor within scope. It must have a commit to amend.

After confirmation, Stackit rewrites the selected commits and restacks their
descendants. You finish on `ui` with your other work intact. Check
`git diff --cached` for skipped changes, including binary files and deletions.
Run `stackit submit` when you want to update the PRs.

## Preview and automation

- `--all` includes tracked edits. Stage new files explicitly with `git add`.
- `--patch` lets you pick edits to stage before choosing destinations.
- `--dry-run` leaves the index and history alone, including with `--all` or `--patch`.
- `--json` previews the plan on stdout. Use `--force --json` to apply automatically matched edits without prompts. New files require `--into` in this mode.

[Related guide](/workflows/daily.md) · [Global flags](/cli/reference.md)
