# Checking Stackit with TLA+

Both `mise check` and Trib's required `formal` check run the full suite.
To run it separately or focus on one model, use the same mise task.

```sh
mise run formal
mise run formal Restack
mise run formal AnchorReplay
mise run formal Reservation
mise run formal Metadata
mise run formal Worktree
mise run formal Checkout
mise run formal Ownership
mise run formal WorktreeLifecycle
mise run formal WorktreeCleanup
mise run formal AnchorRemoval
mise run formal WorktreeUndo
mise run formal WorktreeConcurrency PathRepair WorktreeCrash
mise run formal Handoff ArchiveRecovery WorktreeGraph UndoTransfer
mise run formal Progress
```

You need Git, Go and mise. On Linux x86-64 and ARM64 and on Apple Silicon,
mise installs [TLX 0.4.1](https://github.com/tlaplus-x/tlx/releases/tag/v0.4.1).
The runner uses TLX's interpreter in TLC compatibility mode with a single
worker. This keeps the small models quick to start and the counterexample
schedules reproducible. A failed check stops the run.

Use `mise run formal:tlc` to compare the same suite against reference TLC,
or `mise run formal:tlc WorktreeUndo` to focus on one model. This installs
a pinned Java runtime and caches a checksum-verified TLC jar. Platforms
without a supported TLX binary use this checker by default. Ordinary Go
tests need neither checker.

Every safety model must pass with its protections enabled and reach a successful
outcome. Each named fault must break its expected invariant. The runner
checks the counterexample against the interruptions a real Git fixture
can reproduce, then requires the individual Go tests to pass.

## Dependent worktrees

[Worktree.tla](../formal/Worktree.tla) follows two checkouts based on the same
source branch. One has an uncommitted file. The checker explores a rename, a rewrite
that drops the source name, a landing, release of the hold, local and global
restacks, and cleanup. Each operation is an atomic command in this model.
It excludes concurrent writes within a command and the contents of a rebase.

| Fault | Expected violation |
| --- | --- |
| `dropBase` | `LiveBases` rejects removing a branch that still has consumers. |
| `partialRename` | `LiveBases` catches a rename that leaves one stale reference. |
| `ignoreHold` | `HoldDirty` catches moving a dirty worktree onto trunk. |
| `firstReady` | `LiveBases` catches cleanup after only the first consumer restacks. |

The [Git fixture](../internal/integration/worktree_retention_test.go) checks
branch tips, dependency names and the saved file before allowing cleanup.
It exercises both the original and renamed source. A successful execution
must reach cleanup after both consumers move to trunk. Separate fixtures
cover [branch removal](../internal/integration/worktree_dependency_test.go)
and holding a running session.

## Checkout ownership and recovery

[Checkout.tla](../formal/Checkout.tla) follows one checkout, one claimant
and one cleanup. A claim can arrive between inspection and the final
session check. The session lock covers that check and Git removal.
The model also allows an interruption after restore has verified the
files and released Git’s worktree lock but before deleting the ZIP.
A successful path must complete a retry and eventually remove the checkout.

| Fault | Expected violation |
| --- | --- |
| `staleCheck` | `KeepOwner` catches removal based on the initial session snapshot. |
| `earlyUnlock` | `KeepOwner` catches a claim accepted between the final check and removal. |
| `doubleUnlock` | `RetryCompletes` catches a retry that leaves the verified archive behind. |

The [cleanup fixtures](../internal/integration/worktree_claim_cleanup_test.go)
claim a real checkout during the ignored-file scan and probe the lock at
the moment Git would run. The [restore fixture](../internal/integration/worktree_archive_test.go)
recreates the interruption and checks both changed content and a new lock
before retrying. The model assumes stable file contents and no external
Git commands during a restore. It does not model ZIP contents or file
system durability.

## Metadata transactions

[Metadata.tla](../formal/Metadata.tla) follows a single transaction changing
a shared lock and a local frozen flag. One other process edits a different
field in either tier after that tier has been read. The transaction must
preserve the edit and publish both tiers together. After a rejection a new
transaction must succeed without rebuilding the engine once the writer stops.

The [Git fixture](../internal/engine/transaction_race_test.go) runs 20 cases.
Each of the two refs can start absent or present. The writer acts between
reads on the shared tier, or before or after staging on either tier. The
fixture compares both ref IDs across rejection, retries, then checks the
result through a fresh store. This covers a single retry and excludes
standalone writes, deletes and the backoff in `WithRetry`.

| Fault | Expected violation |
| --- | --- |
| `adopt` | `Preserve` detects staging with a newer version than the record read. |
| `blindCreate` | `Preserve` detects overwriting a concurrently created ref. |
| `split` | `Atomic` detects a shared write despite a local conflict. |
| `keepCache` | `FreshRetry` detects a second rejection from stale cached versions. |

## External queue reservations

[Reservation.tla](../formal/Reservation.tla) races a stack against its prefix.
Each reads the shared member before an atomic push. A stale lease must leave
no partial utility branch or locks. A lost push or PR reply permits one
retry. An abort before PR creation releases the members and keeps a closed
marker. A member change before final verification blocks success.

| Fault | Expected violation |
| --- | --- |
| `noLease` | `Exclusive` prevents stealing the prefix's reservation. |
| `split` | `Complete` prevents publishing a utility head without its members. |
| `reopen` | `Retired` prevents creating a PR for an aborted candidate. |
| `duplicate` | `OnePR` prevents a second creation after a lost reply. |
| `stale` | `Prepared` requires rechecking the member after publication. |

The [fixtures](../internal/actions/merge/external_race_test.go) use a bare Git
remote and a fake forge. The model treats publishing the prefix as one
competing push and assumes withdrawal before abort. It excludes finalization,
queue approval and changes after the last observation. The [schedule
mapping](../formal/protocol.go) rejects unknown interleavings.

## Worktree anchor replay

[AnchorReplay.tla](../formal/AnchorReplay.tla) checks which changes a child
keeps when its worktree marker moves to trunk. A recorded fork above the
merge base can be a local Git commit or the old tip of a parent that landed
with rewritten history. Only matching evidence of a landing permits skipping
that change. The success path switches a dependent marker to trunk, restacks
its child, then preserves a new local commit on the same marker.
The model also checks a detach followed by ordinary restack. Detach records
the inherited boundary so later restacks include the anchor's local commits.

| Fault | Expected violation |
| --- | --- |
| `trustFork` | `KeepLocal` catches dropping a local commit recorded as a child's fork, including on older branches. |
| `detachTrunkFork`, `detachSourceFork` | `KeepLocal` catches recording the local anchor tip as the replay boundary during detach. |
| `trustDependent` | `KeepLocal` catches dropping a Git commit made on top of a `--from` source. |
| `loseSource` | `ExactReplay` catches replaying the source along with the local change after the source lands. |
| `moveAlone` | `KeepLocal` catches clearing the only ref carrying a local commit. |
| `staleChild` | `KeepLocal` catches relying on a child that another writer replaced after planning. |
| `forgetParent` | `ExactReplay` catches replaying a landed parent after cleanup and restack run separately. |
| `forgetSource` | `ExactReplay` catches losing the old source boundary when a dependent marker moves first. |
| `reuseSource` | `KeepLocal` catches applying a previous source's landing to a new local commit. |

The model tracks change identities above the merge base, one selected child
at a time and one competing ref update. It assumes accurate landing detection
and abstracts away patch contents and conflict resolution. The Git fixtures
check [local commits and ref races](../internal/integration/restack_worktree_anchor_test.go),
[edited squash merges](../internal/integration/sync_worktree_landed_parent_test.go)
and [dependent markers](../internal/integration/worktree_dependency_test.go).

## Prepared restack

[Restack.tla](../formal/Restack.tla) starts after successful preparation of
`main → a → b → c`. A linked worktree holds `b`. The checker explores one competing
commit on `c`, one metadata edit on `a`, one file save in `b` and cancellation
between publishing `b` and refreshing its checkout. The save can overlap an
incoming change or affect an unrelated file.

The model treats a conditional ref transaction as atomic. It splits worktree
inspection, the last safety check, publication and checkout into separate steps.
A hold leaves the branch and its descendants untouched. A collision after
the last check can stop the run with the refs moved and the file intact.
The model assumes Git's two-tree checkout semantics. It does not model writes
inside a Git operation, process crashes, replay content or other stack shapes.

| Fault | Expected violation | What the Go test protects |
| --- | --- | --- |
| `lateTip` | `KeepCommit` | A commit after validation cannot become the expected tip for an older replay. |
| `noLease` | `KeepMetadata` | A concurrent metadata write rejects the ref transaction. |
| `noRecheck` | `HoldDirty` | A save before the last worktree check holds the branch. |
| `hardReset` | `KeepSave` | A save after publication survives checkout. |

[Replay.tla](../formal/Replay.tla) checks the other direction. The Go fixture
records successful branch updates and saves, then reads the file and refs
back. Replay infers preflight and initial inspection before the first event,
the final check before publishing `b`, and checkout after any save injected
by that publication. It also checks reported holds and errors. Adding a
child update after a hold or reporting a lost edit must fail replay.

When a schedule changes, compare the trace with the Go calls before updating
the mapping in [replay.go](../formal/internal/replay/replay.go). Add an injection point if the
fixture cannot reproduce the order. Keep the failing schedule as a Go test.

## Worktree ownership

`mise run formal Ownership` checks [two competing registrations](../formal/Ownership.tla)
after both writers saw free names. They share either an anchor or a canonical
path. Each successful writer must hold both claims until release. The loser
can then retry and release its own pair. The model treats Git's ref transaction as
atomic and assumes stable path resolution. It excludes legacy registrations
and direct edits to Git refs.

The [fixture](../internal/git/worktree_registration_test.go) bypasses the
engine preflight to exercise the create-only transaction. It checks the
exact refs and blob IDs before and after rejection, release and retry,
including two spellings of one path. Blind writes violate `UniqueAnchor`
or `UniquePath`. A split write or leaked reverse claim violates `Paired`.

## Ownership transfers

`mise run formal WorktreeLifecycle` follows [a child branch](../formal/WorktreeLifecycle.tla)
through attach, legacy repair or detach. The [Git fixtures](../internal/actions/worktree/transfer_test.go)
interrupt the registration write, check rollback, and retry. They also
query the mutation guard while a new anchor has no registration and with
a stale path after publication. A missing owner must block edits. An anchor
name alone cannot authorize a different checkout.

The model checks the guard at lookup time. It assumes a stable graph during
each lookup and successful compensating Git operations. It does not cover
process death during rollback or a second transfer after authorization.
`lostLegacy` and `lostChild` exercise restoration of the old registration
and parent respectively.

## Automatic cleanup and sessions

[AnchorRemoval.tla](../formal/AnchorRemoval.tla) checks that retiring a
worktree marker leaves a local commit reachable from another branch.
After inspection, plain Git can add another commit on the anchor, reset
the protecting branch, or delete it. Ignoring the local commit or
omitting a ref check must violate `KeepWork`. After a refusal, Git can
create a rescue branch and a fresh inspection can authorize removal.
The model assumes atomic Git ref updates.
[Removal fixtures](../internal/actions/worktree/actions_test.go) cover
detach, force, prune, and each of these ref races, including a fresh
retry after creating the rescue branch. The [sync fixture](../internal/actions/sync/worktree_cleanup_test.go)
checks automatic cleanup, including ref publication before the last
protecting child disappears. [Rewritten landing fixtures](../internal/integration/sync_anchor_cleanup_test.go)
check squash and rebase landings, stale merged PR state, and an archive ref
lock. The model requires the exact anchor commit to remain recoverable and
holds both the checkout and child when the archive write fails. Git checks
the observed anchor, child, metadata and trunk refs when publishing the
archive. The model assumes those refs stay stable through subsequent
checkouts and branch cleanup.

The same model checks a plain Git commit made on an anchor after creating a
child. A verified independent landing must clean up the child and keep the
local anchor tip and checkout. A reported landing or a locked child ref must
leave the child in place. Git-backed fixtures exercise merge, squash, and
rebase landings, plus a retry after releasing a child ref lock.

`mise run formal WorktreeCleanup` checks [sync cleanup](../formal/WorktreeCleanup.tla).
The checkout running sync must survive automatic cleanup. The Git fixture
also checks that an invocation from the main checkout can finish cleanup.
A managed checkout can have a draft, ignored files, a starting process,
a child that outlives its launcher, or an unreadable session record.
Automatic cleanup must retain interrupted sessions even after the child exits.
The [session fixtures](../internal/integration/worktree_session_test.go)
use real processes and also check cleanup after release.

Post-create hooks publish the registration with a setup record that tracks the
launcher. While the hook runs, both automatic cleanup and forced explicit
removal must preserve its checkout. A hook that returns after cancellation
releases the setup record and allows cleanup to proceed. If the launcher
crashes during the hook, automatic cleanup retains the interrupted checkout
while the child lives and after it exits. Explicit removal may clear that
interrupted checkout. The [hook fixtures](../internal/integration/worktree_hooks_test.go)
exercise these cases with real Git worktrees.

For a linked checkout holding a landed parent, sync prepares the child's
new parent before removal. If applying the update fails, it must restore
the checkout. The [Git fixtures](../internal/integration/sync_cleanup_safety_test.go)
cover inspection, preparation, application, recovery and retry.

The model assumes stable files and session state from inspection through
removal. [Checkout](../formal/Checkout.tla) separately covers a claim racing
with cleanup. Explicit removal is modeled for managed post-create setup.
Writes during Git removal are out of scope.

## Aborting a restack that moved a sibling

`mise run formal WorktreeAbort` checks [conflict rollback](../formal/WorktreeAbort.tla).
The model starts after the interrupted restack has moved a sibling. It checks
that refusal keeps the rebase live, that a new commit, metadata change, edit,
untracked collision or ref lock prevents cancellation, and that a successful abort
reattaches HEAD and restores both the ref and checkout. When continue
moved only the ref, abort preserves the existing draft and refuses if
the user has since changed the index or tracked files. The
[Git fixtures](../internal/integration/abort_worktree_test.go) also check
retry after a collision, older continuations, and moves in earlier groups.
The [prefix rename fixtures](../internal/integration/undo_prefix_test.go) check
rollback through metadata left under the old name and retry after clearing
a ref lock. Git prepares the entire ref transaction before abort unwinds the
conflict.

[`AbortBranches`](../formal/AbortBranches.tla) checks branch changes
between the conflict and rollback, including a rename after Git aborts
but before Stackit publishes the rollback. A plain Git branch added,
removed or renamed outside the stack must survive in its new state.
Deleting a branch needed by rollback blocks the operation until the user
recreates it at its checkpointed tip. The [Git fixtures](../internal/integration/abort_external_refs_test.go)
also save a new commit on a branch after a manual Git abort. This model
covers one external change and one previously moved stack branch.

The checkout scenario checks that tracked edits, including a staged gitlink,
block rollback after a manual Git abort, while pointer-only submodule drift
allows rollback. If Git brings an autostash back during abort, Stackit
preserves those edits and the pending rollback, and reattaches HEAD when
Git allows it. The user can stash their edits and retry after Git has
unwound the rebase. The [submodule and autostash fixtures](../internal/integration/abort_rebase_checkout_test.go)
and [manual Git abort fixture](../internal/integration/abort_preserves_work_test.go)
exercise these paths against Git.

The [retry fixture](../internal/integration/abort_retry_test.go) also commits
the restored edits before a second abort. `KeepRetryCommit` rejects retries
that would rewind a new branch tip or abandon a detached commit. Stashing
instead still allows rollback of the changes made by the original command.

`mise run formal AbortConflict` checks [the first abort attempt](../formal/AbortConflict.tla).
Stackit records the branch tips eligible for rollback and the detached tip
where Git stopped. A commit on a branch or on detached HEAD can block abort
during the conflict or after a manual Git unwind. The detached tip guard
also applies during a conflict with snapshots disabled. The checkpoint
advances when Stackit publishes its own changes during continue. The
[Git fixtures](../internal/integration/abort_conflict_commit_test.go) also
check that abort can proceed after Git replayed earlier commits before
stopping.

The [rebase progress fixtures](../internal/integration/abort_rebase_progress_test.go)
run Git's own rebase continue and skip commands before abort, both at the next
conflict and after Git finishes. Stackit verifies each replayed commit's
reflog entry and its parent back to the conflict checkpoint. An ordinary
commit or a missing entry breaks that chain even when Git replays more
commits afterward. For a live v0.32.0 continuation, Stackit can verify the
replay back to its base using Git's rebase state. Reversing an earlier branch
move still needs a recorded branch tip. A finished v0.32.0 rebase has no
conflict checkpoint to verify detached HEAD.

[UpgradeRecovery](../formal/UpgradeRecovery.tla) starts with a v0.32.0
restack that moved a parent before the child conflicted. Abort must refuse
the unverified rollback. Continue can finish the original rebase, but it
must check Git's detached state, original tip and destination before even
staging a resolution. The model varies one of those properties at a time.
A new detached rebase with the same tip and destination is indistinguishable
from the original in the legacy record. A failed undo retains the record,
while a successful undo clears it so it cannot affect the next operation.
The [Git fixtures](../internal/integration/upgrade_recovery_test.go) also
restore staged and unstaged versions of one file from a v0.32.0 snapshot
and verify that its recovery ref and the user's stash survive.

If Stackit can't verify a detached tip, save HEAD on a branch before leaving
it. For a live rebase, run **git rebase --abort** and retry **stackit abort**.
If Git already finished, check out the recorded original tip printed by
Stackit and retry. Stackit still checks that the snapshot can safely restore
any branches it would change. The model assumes Git operations run between
Stackit invocations.

`mise run formal AbortRetry` checks [changes between abort attempts](../formal/AbortRetry.tla).
Git can finish unwinding a rebase before Stackit records HEAD. The
[Git fixtures](../internal/integration/abort_checkpoint_test.go) interrupt
that handoff, commit while detached, or change another branch after
stashing the restored edits. A retry must preserve a popped stash, a
detached commit, and the user's new, reset or deleted branch tip. Once
the user saves any new commit, repairs the branch and stashes edits,
abort can reverse the earlier restack and clear its continuation.
The model covers one earlier move and one conflicting child. External
changes occur between invocations, with no concurrent writes during restore.

`WorktreeAbort` treats the post-unwind safety check and reattachment attempt as
one step. It models a branch becoming occupied after preflight and assumes
stable checkout locations and refs during restoration. The implementation
uses a two-tree checkout to protect edits during refresh. A failed refresh
after ref publication still needs manual inspection.

## Recovering with submodules

`mise run formal SubmoduleRecovery` checks the shared abort and undo
[checkout guard](../formal/SubmoduleRecovery.tla). A peer can add nested
untracked output, edit a tracked nested file, move the nested HEAD, or
stage a new gitlink before the guard reads status. A staged gitlink
must keep recovery pending even with `submodule.<name>.ignore=all`.
Unstaging the gitlink allows a retry. Changes inside the submodule,
including staged edits to nested files, survive the rollback. Abort
and undo disable implicit recursion during Git abort and snapshot restore.

With `submodule.recurse=true`, abort and undo record index gitlinks before
Git unwinds a conflict. The unwind can restore the old gitlink while the
submodule still has the commit checked out during conflict resolution.
After recovery, each changed gitlink gets a non-forcing checkout if the
submodule is initialized, clean and still at its recorded commit. The same
checks repeat for nested gitlinks at each level, using local objects and
protecting ignored files. Local changes, a diverged HEAD or a failed switch
produce a warning. The model checks the timing of the index read and tracks
an optional second level that must follow the first after a clean restore.

The [Git fixtures](../internal/integration/abort_rebase_checkout_test.go)
exercise both commands with `submodule.recurse=true` and inject edits
after Git unwinds a conflict. They also run `git submodule update` during
conflict resolution, undo a recursive restack with two levels of submodules,
and verify that a subsequent `modify -a` keeps the restored gitlink. The
model keeps the same initialized submodule path in both trees and excludes
writes after the status read.

## Undo alongside a sibling checkout

`mise run formal WorktreeUndo` checks [snapshot restoration](../formal/WorktreeUndo.tla)
with one sibling and one competing local commit. Earlier changes to checked
out branches, their metadata and managed descendants must block restoration.
A late sibling commit survives because the restore omits unchanged refs.
A concurrent change to a ref being restored rejects the transaction,
including branch and metadata deletions.

The [Git fixtures](../internal/engine/undo_worktree_test.go) inject commits
just before publication and compare the actual refs. The model treats
inspection as one step and assumes stable checkout locations and registrations.
It excludes file restoration, Git operations in progress and changes to
unheld branches outside managed stacks.

[UndoRetry](../formal/UndoRetry.tla) covers a refusal on a dirty checkout
followed by a stash and a fresh invocation of undo. The retry rechecks
tracked edits, untracked paths that collide with the saved tree, and
whether a branch it would remove is now checked out by another worktree.
An explicit undo can still remove an unheld branch with a newer commit.
The fixture saves that commit with a tag and checks that the tag survives.
It restores the snapshot's captured edits while leaving the user's new
stash intact. The [Git fixtures](../internal/integration/undo_retry_test.go)
exercise staged and unstaged edits and each of these external changes.
The model considers one change after stashing and treats each invocation
as a single step.

[UndoPrefixSwap](../formal/UndoPrefixSwap.tla) covers the extra transaction
needed when the name to restore is a prefix of a newer ref, or vice versa.
Undo temporarily saves the conflicting refs before publishing the snapshot.
A competing registration blocks publication. If another writer takes the
old ref name during undo, the saved refs remain available for recovery.
The model abstracts Git namespaces to two names and assumes each ref
transaction applies atomically.

## Replay of worktree events

The Go runner reads ordered `worktree-event` observations from each required
Git fixture. [WorktreeTrace](../formal/WorktreeTrace.tla) supplies a cursor
per execution. [OwnershipReplay](../formal/OwnershipReplay.tla) advances
the same registration actions as Ownership while matching observed writes,
rejections and releases. A missing observation, impossible transition,
truncated execution or extra operation after completion fails verification.
The runner also tests rejection of deliberately corrupted traces.

## Concurrent CLI commands

`mise run formal WorktreeConcurrency` checks [publication authority](../formal/WorktreeConcurrency.tla).
The CLI reserves ownership before loading the engine. Content commands can
run together on flock platforms and Windows. Attach, detach, repair, prune and remove
need exclusive access. A conflicting command fails immediately so nested
hooks cannot deadlock. [Fixtures](../internal/integration/worktree_authority_test.go)
pause at the command callback and retry after release. One fixture exits
with the reservation held and checks that another checkout can retry.
The kernel releases the lock on process exit on Linux, macOS, the supported
BSDs and Windows. Other systems serialize using a directory and require
manual inspection of a stale lock. This model excludes
raw Git, direct engine calls, sync and changes outside those reservations.

## Repair after interruption

`mise run formal PathRepair` checks [reverse claim cleanup](../formal/PathRepair.tla)
after a legacy removal lost its forward ref. A restart discards the scan.
[Two Git clients](../internal/engine/worktree_repair_race_test.go) publish a
pair between scans or reclaim a path just before deletion. Repair must read
the reverse index first and condition deletion on the observed blob.
The model assumes distinct registration blobs and atomic paired creates.

## Restarting a worktree transfer

`mise run formal WorktreeCrash` explores [two interruptions](../formal/WorktreeCrash.tla)
starting with a new hidden anchor. Restart chooses an action from the
remaining parent, checkout and registration. [Git fixtures](../internal/actions/worktree/recovery_test.go)
unwind without running rollback after reparenting, checkout creation,
checkout removal, unparenting or anchor deletion. A new engine retries
attach or detach, then runs repair twice. They verify the original commit
and any new draft. A Git checkout can also be interrupted after registration
of its path but before populating files. Stackit requires the user to finish
that checkout before claiming it. The model assumes a single child, atomic
ref updates and explicit retry. It excludes host power loss.

## Session handoff during cleanup

`mise run formal Handoff` checks [cleanup after preflight](../formal/Handoff.tla)
and [replays](../formal/HandoffReplay.tla) the observations from [Git](../internal/integration/worktree_handoff_race_test.go).
A stale renew or release using the same PID cannot affect a new session.
Sync rechecks the checked-out branch, ignored files and claim under the
checkout lock. The lock coordinates Stackit claims. Raw Git and editors
can still write during or after the final scan.

## Archive recovery

ArchiveRecovery starts with a verified ZIP and one of two matching files on
disk. This covers interruptions during both retirement and unpack. Retries
must preserve conflicting edits and replacement locks. The fixtures recreate
both the partial checkout and the state after Git unlock. The model treats
validation and each file operation as atomic and excludes concurrent writes
inside an operation, filesystem damage and power loss.

## Transitive worktree dependencies

WorktreeGraph checks a three-level dependency chain. Renaming the source
updates only the immediate pin. Detaching either dependent converts its pin
to an ordinary parent edge and leaves the other edge intact. Git fixtures
compare all three tips and check both detach orders. Worktree separately
covers fan-out, landing and dirty peers.

## Ownership changes during undo

UndoTransfer models changes to the registration or parent metadata of an
unchanged ancestor between inspection and publication. Undo verifies those
refs (including absence) inside the same Git transaction as the restore.
The CLI reserves exclusive ownership for undo and abort. Git checkout state
is checked separately. A direct Git checkout or filesystem edit racing the
transaction remains outside the guarantee.

## Progress under weak fairness

The Progress check reuses the safety models and allows stuttering. Weak
fairness requires a continuously enabled action to eventually run. In the
bounded ownership, path repair and crash models this applies to the next
state-changing step, including retries, releases and saving a draft. The
properties require that both writers eventually release, repair stabilizes with no
orphan, and recovery finishes after at most two modeled interruptions.

Abort must finish if its checkout and branch tips stay safe and the
user keeps retrying. Cleanup must finish if it stays eligible.
Once the source lands and the dirty checkout clears, fair global
restacks and cleanup must eventually
retire the source. These are conditional guarantees. No time bound is
assumed and a permanent hold can block progress indefinitely. Each model
also drops fairness at a specific step and must yield a temporal violation.
