# Metadata Storage

This document describes the metadata system used by Stackit to track branch relationships, PR information, and stack-level data. All metadata is stored in Git refs, enabling atomic updates and sync across machines.

## Overview

Stackit uses **Git refs** as the storage mechanism for all metadata. Metadata is stored as JSON blobs, with refs pointing to blob SHAs. This approach provides:

- **Atomic updates**: Multi-ref changes via `git update-ref --stdin`
- **Version control**: Metadata history via reflog
- **Sync capability**: Push/fetch metadata alongside code
- **No external dependencies**: Everything lives in the Git repository

## Ref Namespaces

Stackit uses the following ref namespaces:

| Namespace | Purpose | Synced to Remote |
|-----------|---------|------------------|
| `refs/stackit/metadata/{branch}` | Per-branch metadata (parent, PR info, scope, etc.) | Yes |
| `refs/stackit/local-metadata/{branch}` | Local-only branch state (frozen, pending submit, cached IDs) | No |
| `refs/stackit/stacks/{stack-id}` | Stack-level metadata (title, description) | Yes |
| `refs/stackit/remote-stacks/{stack-id}` | Fetched remote stack metadata (read-only) | N/A (fetched) |
| `refs/stackit/undo/{snapshot-id}` | Working-tree captures anchored to an undo snapshot | No |
| `refs/stackit/undo-backup/{id}/...` | Refs saved while undo replaces conflicting ref names | No |

Undo removes these temporary backup refs after publishing the snapshot or
putting the original refs back. If another Git operation prevents recovery,
the error gives a `git for-each-ref` command to locate the saved values.

## Reading a stack during one operation

Call `Engine.StackSnapshot(ctx, strategy)` once and pass that view through
discovery and rendering. It captures branch metadata and HEAD, then indexes
depth, effective scope, sorted children, and stack roots. `StackRoot(name)`
returns the direct child of trunk in constant time, or an empty string for
trunk and disconnected branches. `CyclicBranches()` lists branches whose
parent edges the snapshot ignored to break cycles. Git metadata stays intact.

Use `Stack(root)` for one independent stack or `SelectStacks(roots)` for an
ordered selection. An empty selection includes every stack. A `Stack` keeps
the full membership for commands. Its `DisplayBranches()` iterator hides
the worktree anchor and adjusts parent and depth on copies.

`BranchNames` keeps traversal order. Its `Set()` method creates a
`BranchNameSet` for repeated membership checks. Snapshot accessors return
copies, so sorting a selection leaves the snapshot's order intact.

For HTTP responses, `SnapshotForDisplay` also captures local branch tips and
stack descriptions. It retries if a rebuild publishes another generation
during capture. History, diffs, and restack status use those captured tips.
Remote refs and GitHub checks are separate observations. The generation
identifies the engine's cached branch list and metadata within one process.
External Git writes can precede the watcher's next refresh.

Use `stackview.ForStacks` or `stackview.ForBranches` to select the rows for
a response. Stack summaries use local facts alone. For details, call
`WithDetails` once on the selection before iterating. It returns a view
with Git and GitHub data batched across all selected branches.

`BranchRanges(names)` groups captured revisions for batched Git reads.
`Heads()` includes known tips even when a parent is missing. `HistoryRanges()`
requires both endpoints and skips trunk. Equal endpoints describe an empty
branch. Command reads preserve per-branch errors so callers can distinguish
a failed read from an empty history.

Graph methods returning `Branches` resolve live handles for command callers.
Use fresh validation and the existing metadata transactions for mutations.
A snapshot cannot authorize a write or replace a compare-and-swap check.

## Undo Snapshot Captures

**Refs**: `refs/stackit/undo/{snapshot-id}` and `refs/stackit/undo/{snapshot-id}-untracked`

**Source**: `internal/engine/undo.go`

A snapshot records branch and metadata SHAs (`.git/stackit/undo/*.json`), which
is enough to roll refs back but not enough to put the user back where they
started. Commands like `modify` and `create` turn the working tree into a
commit, so rolling that commit away without the working tree deletes work the
user never committed themselves.

Snapshots taken by those commands therefore also capture the uncommitted state:

- a stash commit (`git stash create`) holding tracked modifications and the
  index, which preserves the staged/unstaged split on restore
- a separate commit holding untracked, non-ignored files, which stashes exclude
  but `git add -A` would have committed — taken only when the command is about
  to run `git add -A` itself (see below)

For intent-to-add files (`git add -N`), Git cannot create a stash directly.
Capture retries with those paths staged in a temporary index and records their
intent-to-add flags in the snapshot. Restore reapplies those flags after the
stash, preserving file contents and the original staged/unstaged split.

Capturing is opt-in per command, as a level (`SnapshotOptions.Capture`, or
`actions.WithWorktreeCapture(level)`). Each level costs more than the last, so
every invocation asks for the cheapest one that covers what it will stage:

| Level | Records | Used by |
|-------|---------|---------|
| `WorktreeCaptureNone` | refs only | everything else, including `restack` and `sync` |
| `WorktreeCaptureTracked` | the stash | `create` and `modify` committing what is staged, `--update`, `--patch`; every `absorb` |
| `WorktreeCaptureUntracked` | the stash and untracked files | `create --all` (or accepting its interactive stage-all prompt), `modify --all`, `split` |

- **Nothing for reconcilers.** `restack` and `sync` hold back a worktree with
  uncommitted changes instead of rebasing it, so they can neither consume such
  work nor destroy it on rollback. A capture there would be ~35ms of wasted
  `git stash create` per invocation on a 30k-file repository.
- **Tracked is enough for files the user staged.** A new file the user staged
  before running the command is in the index, so the stash holds it.
- **Untracked capture only for `git add -A`.** It reads and hashes every
  untracked, non-ignored file in the tree, so it runs only when the command is
  about to `git add -A` them into a commit. `absorb --all` stages with
  `git add -u`, which never touches untracked files, so `absorb` never needs it.

Both are unreachable commits, so each is anchored under `refs/stackit/undo/` —
otherwise `git gc` is free to collect the user's work — and both are deleted
when the snapshot that owns them is pruned by `undo.depth`.

Snapshots live under `<git-dir>/stackit/undo`, resolved with `git.GetGitDir`
rather than by joining `.git` onto the repo root. A linked worktree's `.git` is
a file, so the naive path lands under a file and every snapshot write fails —
silently, since snapshots are best-effort — in exactly the checkout the worktree
workflow tells you to run `modify` from. Resolving the git directory also gives
each worktree its own undo stack, which is what you want: a capture holds the
uncommitted state of the tree it was taken from, and applying it to a different
worktree would be wrong.

`abort` and `undo` restore refs first, then re-apply the capture onto the
rolled-back tree: the tracked stash, then the untracked files. Restoring an
untracked file never overwrites a file that currently exists on disk, including
files or symlinks that obstruct a captured path's parent directories. If manual
recovery is needed, extract the capture with `git archive` into a new, empty
directory. The stash
apply is an ordinary `git stash apply`, so it does merge into whatever the
working tree holds — which is why `undo` refuses to run against a dirty tree it
did not capture. It also refuses before moving refs if untracked files would
be overwritten by the restored tree, including file/directory collisions.

### Which snapshot abort rolls back to

`abort` restores the snapshot named by `SnapshotID` in the continuation state
(`.git/.stackit_continue`), written by `enterConflictWorkflow` (`internal/actions/common.go`) from
`Engine.LastSnapshotID()` — the snapshot the halted command itself recorded.

It restores that snapshot or nothing. When the field is empty, or the snapshot
has aged out of the undo stack, `abort` unwinds the Git state, says it has no
rollback point, and points at `stackit undo` for a manual choice. Reaching for
the newest snapshot on disk instead is what let a conflicted `reorder` or
`delete` roll the repository back past an unrelated `create` and delete the
branch that `create` had made.

Failed snapshot attempts and commands with snapshots disabled clear the current
rollback binding, so a reused server engine cannot inherit an earlier command's
snapshot.

Any command that can enter the conflict workflow therefore needs a snapshot of
its own, taken before its first mutation. Commands take one as late as that rule
allows: `submit` only when a branch actually needs restacking, `reorder` only
once the order has changed, and `restack` only when `plan.HasWork()`.

`sync` is the exception that shows where the line is. Its conflict comes from
the restack phase at the very end, but by then it has already updated trunk,
deleted merged branches, and reparented their children. Snapshotting at the
restack phase would be cheaper and would still bind `abort` to the right
command — but `abort` would report that it restored the state before `sync`
while leaving every one of those deletions in place. So `sync` snapshots before
`syncFetchedTrunk`, its first visible ref move, and a sync that turns out to
have nothing to do pays for one anyway.

## Branch Metadata (`Meta`)

**Ref**: `refs/stackit/metadata/{branch-name}`

**Source**: `internal/git/metadata.go` (`Meta`)

Branch metadata stores the relationship between branches and associated PR information.

### Fields

| Field | Type | Description |
|-------|------|-------------|
| `parentBranchName` | `*string` | Name of the parent branch |
| `parentBranchRevision` | `*string` | Git SHA of parent at time of divergence (for detecting when restack is needed) |
| `landedParentRevision` | `string` | On a child reparented to a worktree anchor, records the fork point it can skip because the old parent landed. Cleared when the parent or fork point changes. On an anchor that switched to trunk, preserves the landed source tip for siblings that still need to restack. |
| `worktreeBaseHistory` | `[]string` | Inherited source commits needed to restack a `--from` worktree after the source changes. An anchor retains the boundaries its children still need. A child restacked separately records its own source revision. |
| `prInfo` | `*PrInfoPersistence` | PR information (number, title, body, state, etc.) |
| `scope` | `*string` | Branch scope for inherited PR prefix (e.g., `"PROJ-123"`) |
| `lockReason` | `LockReason` | Why the branch is locked: `""`, `"user"`, or `"consolidating"` |
| `branchType` | `BranchType` | Type: `"user"`, `"utility"`, or `"worktree-anchor"` |
| `lastModifiedBy` | `*ModifiedBy` | Who last changed this metadata |
| `lastModifiedAt` | `*time.Time` | When metadata was last changed |
| `localOnlyHash` | `*string` | Hash of local-only state for change detection (never pushed) |
| `mergedDownstack` | `[]MergedParent` | Historical parents when reparented (max 5 entries) |
| `stackId` | `*string` | Links branch to stack ref |

### Example

```json
{
  "parentBranchName": "main",
  "parentBranchRevision": "abc123def456",
  "prInfo": {
    "number": 42,
    "base": "main",
    "url": "https://github.com/org/repo/pull/42",
    "title": "[PROJ-123] Add feature X",
    "body": "## Summary\n\nAdds feature X...",
    "state": "OPEN",
    "isDraft": false
  },
  "scope": "PROJ-123",
  "lockReason": "",
  "branchType": "user",
  "stackId": "1706789123456789-feature-x"
}
```

### Lifecycle

| Operation | Effect |
|-----------|--------|
| `stackit create` | Creates metadata with parent name/revision, inherits stack ID from parent |
| `stackit submit` | Updates `prInfo` with PR number, URL, title, body, state |
| `stackit restack` | Updates `parentBranchRevision` to current parent SHA |
| `stackit lock` | Sets `lockReason` to `"user"` |
| `stackit unlock` | Clears `lockReason` |
| `stackit scope set` | Sets `scope` field |
| Merged parent | Adds entry to `mergedDownstack`, updates `parentBranchName` |
| `stackit delete` | Deletes the metadata ref |

---

## Local Metadata (`LocalMeta`)

**Ref**: `refs/stackit/local-metadata/{branch-name}`

**Source**: `internal/git/metadata.go` (`LocalMeta`)

Local metadata is never pushed to remote. It stores per-machine state.

### Fields

| Field | Type | Description |
|-------|------|-------------|
| `frozen` | `bool` | Branch is frozen locally (excluded from restack/submit) |
| `needsPRBodyUpdate` | `bool` | Flag indicating PR body needs update during sync |
| `submitPending` | `bool` | A submit pushed this branch but did not finish writing its PR |
| `navigationCommentId` | `*int64` | Cached GitHub comment ID for navigation commands |

### Example

```json
{
  "frozen": true,
  "needsPRBodyUpdate": false,
  "submitPending": false,
  "navigationCommentId": 12345678
}
```

### Lifecycle

| Operation | Effect |
|-----------|--------|
| `stackit freeze` | Sets `frozen` to `true` |
| `stackit unfreeze` | Sets `frozen` to `false` |
| `stackit sync` | May set `needsPRBodyUpdate` for deferred updates |
| `stackit submit` | Sets `submitPending` before pushing; clears it per branch as each PR write lands |
| Navigation comment posted | Caches `navigationCommentId` |
| `stackit delete` | Deletes the local metadata ref |

---

## Stack Metadata (`StackMeta`)

**Ref**: `refs/stackit/stacks/{stack-id}`

**Source**: `internal/git/stack_metadata.go` (`StackMeta`)

Stack metadata stores information about an entire stack. It survives branch operations like merging the root branch, because it's stored separately from branch metadata.

### Stack ID Format

```
{timestamp-nanos}-{sanitized-root-branch}
```

**Example**: `1706789123456789-feature-x`

The sanitized branch name:
- Contains only alphanumeric characters and hyphens
- Maximum 50 characters
- No leading/trailing hyphens
- Falls back to `"stack"` if all characters are invalid

### Fields

| Field | Type | Description |
|-------|------|-------------|
| `id` | `string` | Stack ID (matches ref name) |
| `title` | `string` | Stack title (displayed in UI) |
| `description` | `string` | Stack description (longer narrative) |
| `createdAt` | `time.Time` | When the stack was created |
| `createdBy` | `string` | Who created the stack (git user name) |

### Example

```json
{
  "id": "1706789123456789-feature-x",
  "title": "Add user authentication",
  "description": "This stack implements OAuth2 authentication with Google and GitHub providers.\n\nPhase 1: Core auth flow\nPhase 2: Provider integrations\nPhase 3: Session management",
  "createdAt": "2024-02-01T10:30:00Z",
  "createdBy": "Jane Developer"
}
```

### Lifecycle

| Operation | Effect |
|-----------|--------|
| `stackit create` (first branch off trunk) | Generates new stack ID, creates stack ref |
| `stackit create` (off tracked branch) | Inherits parent's stack ID |
| `stackit describe` | Sets/updates `title` and `description` |
| Reparenting to different stack | Updates branch's `stackId` to match new parent |
| All branches deleted | Stack ref remains (for history) |

---

## Supporting Types

### LockReason

**Source**: `internal/git/metadata.go` (`LockReason`)

| Value | Description |
|-------|-------------|
| `""` (empty) | Not locked |
| `"user"` | Manually locked by user via `stackit lock` |
| `"consolidating"` | Locked during merge consolidation operation |
| `"draining"` | Locked by `stackit merge drain` while it merges the stack. The generated `stackit.yml` lock check does not block merging on this reason, since drain is the one merging |

### BranchType

**Source**: `internal/git/metadata.go` (`BranchType`)

| Value | Description |
|-------|-------------|
| `"user"` | Normal stacked branch created by user |
| `"utility"` | Created by `stackit merge --consolidate` or internal operations |
| `"worktree-anchor"` | Anchor branch for worktree (has no commits of its own) |

### PrInfoPersistence

**Source**: `internal/git/metadata.go` (`PrInfoPersistence`)

PR information persisted in branch metadata.

| Field | Type | Description |
|-------|------|-------------|
| `number` | `*int` | PR number |
| `base` | `*string` | Base branch name |
| `url` | `*string` | PR URL |
| `title` | `*string` | PR title |
| `body` | `*string` | PR description/body |
| `state` | `*string` | PR state: `"OPEN"`, `"MERGED"`, `"CLOSED"` |
| `isDraft` | `*bool` | Whether PR is a draft |
| `lockReason` | `*LockReason` | Lock status parsed from PR footer |
| `mergeBranch` | `*string` | Merge branch name for consolidated PRs |

### Merge Method Compatibility

PR metadata is part of Stackit's safety model. A PR state of `"MERGED"` means
the branch's changes landed, but it does not imply the branch tip is reachable
from trunk:

- GitHub merge commits preserve ancestry, so the PR branch tip is reachable from
  the base branch.
- GitHub squash merges create one new commit for the combined PR diff; the
  original PR commits are not reachable from the base branch.
- GitHub rebase merges replay commits with new SHAs; the original PR commits are
  not reachable from the base branch.

Code that consumes `prInfo.state`, updates merged metadata, cleans branches, or
restacks descendants must treat all three GitHub merge methods as valid. Do not
use ancestry alone to decide whether a PR's changes landed, and do not treat a
non-ancestor branch tip as proof that a merged PR still needs to be replayed.

### MergedParent

**Source**: `internal/git/metadata.go` (`MergedParent`)

Records historical parent relationships when branches are reparented.

| Field | Type | Description |
|-------|------|-------------|
| `branchName` | `string` | Name of the former parent branch |
| `prNumber` | `*int` | PR number of the merged/closed parent |
| `prState` | `*string` | State when reparented: `"MERGED"`, `"CLOSED"` |

Limited to 5 entries (oldest entries dropped when limit exceeded).

### ModifiedBy

**Source**: `internal/git/metadata.go` (`ModifiedBy`)

Tracks who last modified metadata.

| Field | Type | Description |
|-------|------|-------------|
| `gitName` | `string` | Git user name |
| `gitEmail` | `string` | Git user email |
| `githubUsername` | `*string` | GitHub username (if known) |

---

## Scope Inheritance

**Source**: `internal/engine/types.go`

Scopes are inherited from parent branches. When a branch doesn't have an explicit scope, Stackit walks up the parent chain until it finds one.

| Scope Value | Behavior |
|-------------|----------|
| `""` (empty) | No explicit scope, inherit from parent |
| `"none"` or `"clear"` | Breaks inheritance, children don't inherit |
| Any other string | Scope prefix (e.g., `"PROJ-123"`) |

Scopes are applied to PR titles: `[PROJ-123] Feature description`

---

## Transactions

**Source**: `internal/engine/transaction.go`, `internal/git/metadata_store.go`

Each engine owns a `MetadataStore`. The store handles serialization, caching,
and metadata persistence through a small blob/ref backend; these operations are
no longer part of `git.Runner`.

Metadata updates use transactions for atomicity. A `MetadataTx`:

1. Reads records in batches, retaining the exact blob SHA returned with each value
2. Stages updates and deletions entirely in memory, requiring a prepared read
3. Writes shared and local metadata blobs together in one `git hash-object` invocation
4. Applies all ref changes atomically with compare-and-swap validation
5. Updates engine state on success

```go
tx := e.BeginTx("set parent: feature -> main")
meta, err := tx.ReadMetadata(ctx, branchName).One()
if err != nil {
    return err
}
if err := tx.UpdateMeta(branchName, meta.WithParentBranchName(&parentName)); err != nil {
    return err
}
return tx.Commit(ctx)
```

Pass all known branch names to each read. Staging never rereads ref SHAs, and
commit never replaces the captured versions with newer ones. This detects
changes made after reading, including changes made before staging. A missing ref
is an explicit absent-ref expectation, so a concurrent creation also conflicts.
An existing empty blob retains its SHA and is distinct from a missing ref.

A missing ref reads as an empty record without an error, so a read error always
means a record that exists but could not be loaded. Never substitute an empty
record for a failed read: committing it erases the branch's parent, scope, lock,
or frozen state. Return the error, or skip that branch and report it.

Higher-level operations use `WithRetry` to rebuild and retry concurrent
modifications with exponential backoff. `Commit` itself does not retry.

`PlanRestack` produces a read-only plan. `PrepareRestack` pins the inputs
and returns a `PreparedRestack` plus a separate report. Only the originating
engine can apply the prepared value. Changing the report cannot change which
commits are written. `ApplyRestack` checks the selected branches, their order,
and current branch and parent tips before writing.

Restack replays commits on detached HEAD with Git's automatic ref updates
disabled. `git.RestackCheckouts.Commit` prepares the metadata blob and moves the branch
and metadata together in one conditional ref transaction. A failed blob write
or rejected transaction leaves both refs at their prior values. Updating the
checkout is a separate Git operation. A two-tree checkout compares the old and
new commits and protects edits made after inspection. Restack checks for
cancellation between branches so that a request to stop cannot interrupt that
checkout.

The [metadata model](formal.md#metadata-transactions) checks concurrent writes and retry across both tiers.

### Compare-and-swap on individual writes

CAS is not limited to `MetadataTx`. `WriteMetadata` and `WriteLocalMetadata`
also write conditionally, because two Stackit processes in different worktrees
that each read a branch and then wrote it used to keep only the second write —
silently dropping whatever the first recorded (a parent change, a PR number, a
scope).

Metadata refs point straight at a blob, and `cat-file` already reports that
blob's SHA in its header. Stackit keeps it and requires the ref to still hold
that blob when writing back. A write based on state another process has already
replaced fails and says so.

Details that matter when working on this code:

- **The expectation is what *this process* last read**, not what the ref holds
  now. A write of unchanged content is therefore not short-circuited as a no-op:
  doing so would report success for a ref another process may have moved.
- **Standalone writes retain their legacy unknown-version behavior.** A store
  write without a prior observed SHA is unconditional. Transactions instead
  require preparation and enforce absence when their read found no ref.
- **Every read records the SHA.** `ReadMetadata` populates it for one or many
  branches via `ReadObjectsBatch`. Engine graph loads use this same path, so
  their subsequent writes retain the optimistic-locking expectation.
- **In-process writes outside the store record what they wrote.** A
  `MetadataTx` commit, `MarkBranchesForPRBodyUpdate`, and the restack steps
  that move a branch ref and its metadata ref together all write through
  `UpdateRefs` directly. On success each calls
  `MetadataStore.RecordCommitted(tier, ...)` with the new blob SHA (and, for
  shared metadata, the value). A deleted ref is recorded as **known-absent**.
  The next standalone write then compares against this process's own write, or
  requires the ref to still be missing, so a change another process made in
  between is still rejected rather than overwritten. Without the recording the
  store's SHA would predate this process's own write, and the write would fail
  as "another process changed it".
- **The ref generation is the safety net.** The runner bumps a per-ref
  generation on every ref mutation it performs, and the store records the
  generation with each expectation (shared and local). If the generation has
  moved when a write happens, some in-process path rewrote the ref without
  calling `RecordCommitted`. The write then treats the expectation as unknown
  (unconditional) rather than comparing against a SHA that predates its own
  process's write. This keeps such paths from failing spuriously, at the cost
  of the CAS guarantee for that one write, so new paths that rewrite metadata
  refs should call `RecordCommitted`. Paths that rely on the net today: undo's
  snapshot restore, `RenameBranch`'s local-ref copy, and the direct
  `DeleteRefs` calls in `UntrackBranches`, `DeleteBranch`/`DeleteBranches`,
  `DeleteMetadataRefsBatch` and `Reset`. Undo also rebuilds, and that reloads
  every expectation anyway. The write does
  not re-read the ref to get a fresh expectation: that would adopt a SHA whose
  content the caller never saw, which is an unconditional write in all but
  name.
- **A rejected write drops the cache entry.** The expectation is known-stale at
  that point; keeping it meant a re-read answered from cache, recomputed the same
  expectation, and failed identically forever — harmless in the short-lived CLI,
  a wedge in the long-lived server. This covers transactions too: when
  `MetadataTx.Commit`'s atomic update is rejected, the store forgets the shared
  and local entries for **every** branch the transaction staged
  (`MetadataStore.InvalidateMetadata`), so the next read goes to disk without
  relying on `WithRetry`'s rebuild.

Branch refs rewritten by a rebase are also moved compare-and-swap
(`internal/git/rebase.go`), so a concurrent update in another worktree is
detected rather than overwritten.

**Source**: `internal/git/metadata_store.go`, `internal/git/metadata_cache.go`,
`internal/git/object_reader.go`.

---

## Viewing Metadata

To inspect raw metadata:

```bash
# List all metadata refs
git for-each-ref refs/stackit/

# Read branch metadata
git show refs/stackit/metadata/feature-branch

# Read stack metadata
git show refs/stackit/stacks/1706789123456789-feature-x

# Read local metadata
git show refs/stackit/local-metadata/feature-branch
```

---

## Storage Details

- **JSON format**: All metadata is stored as pretty-printed JSON
- **Blob storage**: JSON is stored in Git blobs (`git hash-object -w`)
- **Ref pointing**: Refs point to blob SHAs (not commits)
- **Atomic updates**: `git update-ref --stdin` for batch operations
- **Reflog**: Updates are recorded in reflog with descriptive messages
