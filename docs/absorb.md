# Absorb Command

## Overview

`stackit absorb` takes staged hunks from your working tree and amends them into the most relevant commits downstack.

At a high level, absorb:

1. Reads staged hunks.
2. Finds the target commit for each absorbable hunk.
3. Rewrites affected branch commits.
4. Restacks upstack branches (configurable via `--restack`).
5. Restores any hunks that could not be absorbed.

Entry points:

- CLI: `internal/cli/branch/absorb.go`
- Action: `internal/actions/absorb/absorb.go`

## Usage

Work from the tip and stage feedback for one or more branches.

```bash
git add policy.txt policy.test routes.txt
stackit absorb --dry-run
stackit absorb
```

- `--review` opens the destination picker for all staged text hunks.
- `--into auth` sends staged text changes and new text files to the latest commit on `auth`.
- `--dry-run` previews without changing the index, history or undo snapshots.
- `--force` skips both review and confirmation.
- `--patch` runs interactive staging first. Preview uses a temporary index.
- `--all` includes unstaged tracked changes. Stage new files explicitly.
- `--restack` selects `all` (default), `current`, `scope` or `none`.
- `--json` emits a single JSON plan. Add `--force` to apply.
- `--show-conflict` displays diagnostics.

## Preconditions

Absorb validates:

- you are on a branch (not detached HEAD),
- current branch is not trunk,
- current branch is tracked,
- current branch is modifiable (not locked/frozen),
- no rebase in progress.

Validation chain: `internal/actions/validation/chains.go`

## Target Selection

Search the current branch and its ancestors newest first, excluding trunk.
When the current branch has a scope, stop at the first different scope.
The matcher in `internal/actions/absorb/target.go` reads each candidate diff
once, groups changes by exact file path and compares changed lines without
context. It accounts for line offsets introduced by intervening edits.
A hunk spanning different owners remains unassigned.

Interactive absorb opens review when a new text file or ambiguous edit needs
a destination. Arrow keys switch hunks and destinations. Space leaves an
edit staged or restores the selection. Enter continues to confirmation.
Manual choices preserve the suggested commit or target a modifiable branch
tip. Binary changes and deletions remain staged.

Unabsorbable types are in `internal/actions/absorb/unabsorbable.go`.

## Apply Phase

Absorb groups hunks by target branch and commit, then applies branch-by-branch in topological order.

History rewrite happens in `engine.ApplyAbsorb`:

- check out the parent base in a temporary detached worktree, keeping ignored local files out of the replay,
- cherry-pick branch commits oldest->newest,
- apply selected hunks and amend when needed,
- check the final trees for collisions with untracked and ignored files in each affected checkout,
- update every affected branch in one Git ref transaction, checking each tip against its reviewed SHA,
- refresh the affected checkouts from their old and new tips.

Implementation: `internal/engine/engine_absorb.go`

## Stash and Restore Safety Model

Absorb saves the index, working tree and untracked files in a private stash commit
under `refs/stackit/absorb/` before rewriting. Stackit restores by commit ID
and deletes the ref only if it still points to the saved commit. A pending recovery blocks a second absorb in the same worktree.

A staged deletion can leave an ignored file or directory where Git needs
to restore a tracked path. Absorb checks the original tree before saving
or cleaning anything. If the paths overlap, move the ignored file aside
or commit the deletion first.

Before publishing a rewrite, Stackit applies the accepted patch to the
original HEAD in a temporary index. The branch updates and the private
stash's new base take effect together. A binary-capable diff from that tree
to the saved index captures everything left staged, including mode changes,
renames, empty files and binary deletions. Stackit applies that diff to the
index and disk, then restores the original unstaged diff and untracked files.

If the rewrite fails, Stackit reapplies the stash with its original index.
If restoration fails, run `stackit abort` after saving any new edits. Use
`git for-each-ref refs/stackit/absorb/` to locate saved work. When recovering
an older shared stash, Stackit leaves it in the stash list and prints its ID.
Verify the restored changes before dropping that legacy entry.
See `internal/engine/absorb_stash.go`.

## Restack Modes

After rewriting, absorb can restack different branch sets:

- `all`: restack descendants from oldest modified branch.
- `current`: restack the path from the oldest modified branch through the current branch and its descendants.
- `scope`: restack within current scope only (falls back to `current` when scope is empty).
- `none`: skip restack.

Mode values are case-insensitive. For any mode narrower than `all`, absorb
warns when descendants of the rewritten commits are left un-restacked
("Skipped restacking N branches...") and points at `stackit restack --upstack`
to finish the job.

The follow-up restack runs in continue-on-conflict mode, never the interactive
conflict workflow: a conflicted stack is held back and absorb finishes on a
clean worktree, pointing at `stackit restack` to resolve. This is deliberate —
the absorbed hunks are already committed by that point, and ending mid-rebase
would make the deferred stash restore pop stashes onto a conflicted worktree
(and its failure path would re-stage already-absorbed hunks, duplicating
them).

Implementation: `internal/actions/absorb/restack.go`

## Conflict and Recovery

When absorb conflicts or is interrupted:

- `stackit absorb --show-conflict` provides context.
- `stackit abort` recovers absorb state.

Abort requires a pending absorb stash for this worktree. It returns to the
saved branch from a detached checkout, refuses to overwrite new work, and
resumes restoration of the remaining staged, unstaged and untracked changes.
Published hunks stay committed. Abort checks each restored layer against
the saved changes before skipping it on retry. It leaves unrelated stashes alone. Use `stackit undo` to roll back previously rewritten branches.

Implementation: `internal/actions/absorb/conflict.go`

## JSON Output

`--json` emits a plan/summary with:

- `current_branch`
- `absorbed[]` (file, lines, target branch/commit, content)
- `unabsorbable[]` (file, lines, reason, content)
- `new_files[]`
- `stack[]`

Implementation: `internal/actions/absorb/plan.go`

## Tests

Primary absorb tests: `internal/actions/absorb/absorb_test.go`

Notable coverage includes:

- scope boundary targeting,
- three-way/intervening commit behavior,
- binary unabsorbable restoration,
- mixed staged and unstaged changes, renames and mode changes,
- abort restoring the worktree’s own stash and preserving unrelated stashes.
