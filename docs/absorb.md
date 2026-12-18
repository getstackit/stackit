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

Common flow:

```bash
git add -A
stackit absorb
```

Useful flags:

- `--dry-run`: show what would be absorbed; no history rewrite.
- `--force`: skip confirmation prompt.
- `--patch`: interactively choose hunks to stage first (`git add -p` behavior).
- `--all`: stage unstaged tracked changes (`git add -u`) before absorb.
- `--restack`: `all` (default), `current`, `scope`, or `none`.
- `--json`: print machine-readable absorb plan/summary.
- `--show-conflict`: show absorb conflict diagnostics.

## Preconditions

Absorb validates:

- you are on a branch (not detached HEAD),
- current branch is not trunk,
- current branch is tracked,
- current branch is modifiable (not locked/frozen),
- no rebase in progress.

Validation chain: `internal/actions/validation/chains.go`

## Target Selection

For each staged hunk:

1. Build candidate commit list from current branch plus downstack ancestors.
2. Respect scope boundaries for downstack search.
3. Skip hunks that are unsupported (`binary`, `new_file`, `deleted_file`).
4. For remaining hunks, run commutation checks against candidate commits.
5. First commit that does not commute is the target.
6. Resolve target commit -> target branch.

If no target is found, the hunk is unabsorbable (`commutes_with_all`).

Unabsorbable types are in `internal/actions/absorb/unabsorbable.go`.

## Apply Phase

Absorb groups hunks by target branch and commit, then applies branch-by-branch in topological order.

History rewrite happens in `engine.ApplyHunksToBranch`:

- checkout parent base in detached HEAD,
- cherry-pick branch commits oldest->newest,
- apply selected hunks and amend when needed,
- move branch ref to rewritten tip.

Implementation: `internal/engine/engine_absorb.go`

## Stash and Restore Safety Model

Absorb saves the index, working tree and untracked files in one `git stash push -u`
entry before rewriting. The message identifies the originating worktree and
branch. A pending recovery blocks a second absorb in the same worktree.

To restore after a successful rewrite, Stackit applies the accepted patch to
the original HEAD in a temporary index. A binary-capable diff from that tree
to the saved index captures everything left staged, including mode changes,
renames, empty files and binary deletions. Stackit applies that diff to the
index and disk, then restores the original unstaged diff and untracked files.

If the rewrite fails, Stackit reapplies the stash with its original index.
A restore error leaves the recovery stash available in `git stash list`.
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
restores the original staged and unstaged changes. It leaves unrelated
stashes alone. Use `stackit undo` to roll back previously rewritten branches.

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
