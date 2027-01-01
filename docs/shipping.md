# Shipping (Merge) System

## Quick Reference

**Commands:**
```bash
stackit merge              # Launch interactive merge wizard (requires TTY)
stackit merge status       # Show your mergeable work
stackit merge status --all # Show entire team's mergeable work
stackit merge next         # Merge bottom PR (fire-and-forget by default)
stackit merge drain        # Merge all PRs bottom-up, waiting for each
stackit merge ship         # Consolidate stack into single atomic PR (waits by default)
```

**Key files:**
- `internal/actions/merge/` - Core merge logic
- `internal/cli/stack/merge/` - CLI commands
- `internal/shippable/` - Shippability analysis and multi-stack consolidation
- `internal/cli/dashboard/shippable.go` - Ship dashboard TUI

**Key differentiators:**
- Octopus merge consolidation (atomic stack merging, not squashing)
- Multi-stack shipping (merge multiple independent stacks atomically)
- Fire-and-forget merging (enable automerge and return immediately)
- Worktree-based conflict detection (test merges without affecting main repo)
- Binary search for working subset (find largest mergeable set when CI fails)

---

## Overview

Shipping stacked changes is fundamentally different from shipping linear PRs. Stackit provides multiple merge strategies optimized for different scenarios, plus advanced multi-stack consolidation for high-velocity teams.

## External merge queues

Use `stackit merge ship --prepare-only` to publish a single consolidation PR
for an external queue. Follow the [handoff and recovery guide](external-queue.md)
to validate the candidate and reconcile its members after landing or withdrawal.

## Auto-merge on submit

`stackit submit --merge-when-ready` turns on GitHub auto-merge for every
submitted PR that targets trunk, unchanged PRs included. The merge method is
`merge.method` from config, or else the first the repository allows of squash,
merge commit and rebase.

A stacked PR is left alone: GitHub merges a PR into its own base, so
auto-merge there would merge the child into its parent branch before the
parent lands. Submit warns about it; run the same submit again once the parent
has landed and the PR targets trunk.

Submit also warns, and still succeeds, when GitHub refuses because the PR can
already merge, the repository does not allow auto-merge, or the PR is in a
native GitHub Stack. Any other refusal fails the submit after the PRs are
written, and running it again retries.

## GitHub Merge Methods

GitHub supports three PR merge methods through the merge button. Stackit must
support all three because repositories can choose any combination of them, and a
stack may be merged by a teammate or automation outside of Stackit.

| Method | What GitHub writes to the base branch | Original PR commits reachable from base? | Detection implications |
|--------|----------------------------------------|------------------------------------------|------------------------|
| Merge commit | A merge commit whose parents include the old base and the PR head | Yes | Ancestry checks work: the PR branch tip is reachable from base. |
| Squash merge | One new commit containing the PR's combined final diff | No | Ancestry fails. Multi-commit PRs may also fail per-commit patch matching because one combined commit replaced many commits. |
| Rebase merge | New commits replaying the PR commits onto the current base | No | Ancestry fails because SHAs are rewritten. Per-commit patch matching usually works, but conflict resolution or rewritten patches can change the result. |

For stacked changes, these differences affect sync, restack, cleanup, and stack
navigation:

- A branch can be merged even when its tip is not an ancestor of trunk.
- A merged parent must be skipped when restacking descendants, or the parent's
  already-landed commits can be replayed into children.
- A merged sibling must never be treated as a new base for an unrelated branch.
- PR state and landed-commit metadata are safety signals, not just display
  fields.

The configured merge method (`stackit.merge.method`, or `--method` on merge
commands) controls how Stackit asks GitHub to merge PRs. It does not limit what
sync/restack must understand: those commands must recognize all three methods
when reading repository history and PR state.

### Native GitHub Stacks

GitHub can refuse the synchronous merge endpoint for a PR that belongs to a
native GitHub Stack (one `submit` created with `--with-native-stack` or
`github.stack`), answering with a 403 that names the asynchronous endpoint. The
bottom PR of a stack has been observed to merge synchronously, so this is a
fallback rather than the default path. On that 403,
`MergePullRequest` (`internal/github/pr_operations.go`) retries through
`merge-async`. It keeps the merge method, uses `direct_merge` to match the
synchronous endpoint, and pins the PR head SHA it read. It follows the request
until GitHub reports `merged` or `failed`, so callers such as `merge next`,
`drain`, and the CI waiter still see a finished merge. A merge still pending
after five minutes, or one GitHub reports as `enqueued`, returns an error
rather than reporting success: neither has landed yet.

After the bottom PR merges, GitHub keeps it listed at the bottom of the Stack
and will not unstack it. The submit that `drain` runs to republish the remaining
branches therefore compares its chain against the PRs still open above the
merged ones (`EnsureStack` in `internal/github/stacks.go`), so the Stack carries
on unchanged instead of being dissolved. Sync likewise leaves a child PR's base
alone while its parent's PR has just merged; branch cleanup reparents it.
`drain` reports any native Stack rebuild, or failure to sync it, as it goes.

When GitHub merges the bottom PR of a native Stack, it can rebase all
remaining branches onto trunk. With `github.stack` enabled, `drain` checks
for that rewrite after its local restack. If all remaining branches matched
the remote before the merge, it compares the two chains commit by commit
from the new trunk. The parent chain, authors, messages, file modes and
blob changes must agree. A mismatch stops the drain for inspection, with the
local branches restacked and nothing pushed. If the local restack is right,
publish it with `stackit submit --stack --update-only --branch <next>` and run
`stackit merge drain` again; the error names the branch.

For a matching replay, Stackit adopts GitHub's commit IDs locally and
publishes the updated parent metadata. This preserves CI runs already
attached to those commits. The stack-order workflow that
`stackit github install` writes allows up to a minute for that metadata to
catch up on a PR newly targeting main. Repositories that installed it before
this wait existed get it with `stackit github install --force`.

If GitHub hasn't rewritten the branches yet, drain uses its usual submit.
A later rewrite can still race the force-with-lease push. In that case
submit retries against the exact rewritten tip only when its tree matches
the local tree.

GitHub does not allow auto-merge for PRs in a native Stack. When enabling it
fails for that reason, `merge --wait` and `drain` fall back the same way they do
for a repository with auto-merge disabled: poll until the PR is mergeable, then
merge it directly. Without `--wait`, the merge fails with a message saying so.
A PR above the bottom of its stack stays blocked until the PRs below it land,
so `merge next --wait` on it waits out the full merge timeout; `drain` always
works from the bottom and is unaffected.

## Merge Status View

Run `st merge status` to see open GitHub PRs, including branches you haven't
checked out. Stackit groups PRs by their GitHub head and base branches and adds
local scope, branch differences and unpublished work. Reading status doesn't
fetch branches or change Stackit metadata.

```text
3 PRs · 1 ready to merge · 2 stacks

add-oauth · auth · 2 eligible to drain
  #41  Add OAuth  ·  ready · @alex
    #42  Cover login  ·  waiting on #41 · @sam
  → st merge drain --count 2 --branch login-tests

fix-search
  #43  Repair search  ·  failed · Test · @alex
```

In a terminal, use ↑/↓ or j/k to inspect a PR, r to refresh and q to quit.
The details show the selected PR's base, checks, unresolved thread count
and URL. Suggested commands apply to the stack and never run automatically.
Pipe the output or pass `--no-interactive` for the text snapshot above.

The default view includes whole stacks containing one of your PRs or an
unpublished local branch. Use `--all` for the team. If GitHub is unavailable,
Stackit warns and shows local work only. Cached PRs have unknown readiness.

Use `--json` for stack totals and per-PR `entries`. The `ready_count` counts
PRs ready at their current GitHub base. A stack can have a ready root and a
blocked child. The `drainable_depth` estimates the linear prefix starting at
trunk that could land in order. Checks and branch protections can change as
each PR is retargeted. The merge commands still run their own preflight.

## Merge Strategies

### Bottom-Up (Individual)

Merges PRs one at a time from the bottom of the stack upward.

```bash
stackit merge next
```

**How it works:**
1. Finds the bottom-most mergeable branch in the stack
2. Enables GitHub automerge (fire-and-forget)
3. Returns immediately - run again to merge next PR
4. After the merge, sync restacks reparented branches and their descendants. Unrelated stacks keep their existing tips.

**Best for:**
- Stacks with fewer than 3 branches
- Incremental shipping as PRs get approved
- When you want granular merge commits

### Drain (Bottom-Up All)

Merges all PRs in the stack bottom-up, waiting for each to complete before proceeding to the next.

```bash
stackit merge drain
```

**How it works:**
1. Creates a plan of all unmerged PRs in the stack
2. For each PR (bottom to top):
   - Enables automerge on the bottom-most unmerged PR
   - Waits for the PR to merge
   - Syncs trunk and restacks remaining branches
3. Repeats until all PRs are merged

Equivalent to running `merge next --wait` in a loop.

**Best for:**
- Fully draining a stack in one command
- CI/CD pipelines that need sequential merging
- Stacks where each PR should land independently

### Ship (Consolidation)

Consolidates the entire stack into a single PR for atomic merging.

```bash
stackit merge ship
```

**How it works:**
1. Creates a "consolidation branch" from trunk
2. Performs an **octopus merge** - a single merge commit with multiple parents
3. Creates a PR for the consolidation branch
4. Waits for CI to pass and the PR to merge (default behavior)
5. Individual PRs are closed with references to the consolidation PR

**Best for:**
- Stacks with 3+ branches
- All-or-nothing deployment semantics
- Features that must ship together

#### Stack Description Prompt

When shipping a stack with **more than one PR** that has no stack description
set, `merge ship` prompts you to add a title before the consolidation PR is
created. The consolidation PR uses the stack title/description for its own
title and body, so setting one keeps the merged PR readable.

- **Interactive:** you are asked `Add a title for this stack now?`. Entering a
  title stores it via `stackit describe` semantics; declining or leaving it
  blank proceeds without a description.
- **Non-interactive or `--yes`:** a warning is printed
  (`Run 'stackit describe' to add one.`) and the ship continues unblocked, so
  CI flows are unaffected.

The prompt is best-effort — cancelling it never aborts the ship.

To skip the prompt entirely, either set a description ahead of time with
`stackit describe`, or automate it with a `pre-merge-ship` hook. Because the
hook runs before the ship checks for a description, a hook that sets one causes
the prompt to be skipped automatically. See
[Auto-generate a stack description before shipping](hooks.md#auto-generate-a-stack-description-before-shipping)
in the hooks guide — including an example that uses Claude Code's
`/stack-describe` command.

### Octopus Merge

The consolidation strategy uses Git's octopus merge feature. Unlike squashing, octopus merge:

- Preserves full history of all branches
- Creates a single merge commit with N parents (one per branch)
- Maintains authorship and commit metadata
- Shows complete branch structure in git log

```
Before:                    After consolidation:

main ─── a ─── b ─── c     main ─────────────────○ (octopus merge)
                                  ↖     ↑     ↗
                                   a    b    c
```

## Multi-Stack Consolidation

Stackit's most powerful shipping feature: merge multiple independent stacks atomically.

```bash
stackit merge ship --stacks stack1,stack2,stack3
stackit merge ship --stacks= --dry-run
```

With an empty `--stacks=`, Stackit selects all eligible stacks and reports any
worktree it skips because the worktree's base branch must land first. In
non-interactive mode, pass `--yes` to proceed with this selection. Named roots
must all exist and be eligible, including in a dry run. Without `--stacks`,
`merge ship` consolidates the current stack (or the target of `--branch` or
`--scope`).

**How it works:**
1. Identifies all independent stacks rooted at trunk
2. Creates a temporary worktree to test merge feasibility
3. Attempts global octopus merge of all selected stacks
4. If successful, creates single consolidation PR
5. If merge fails, identifies conflicting stacks
6. Runs local CI to validate combined code

### Conflict Handling

When multiple stacks can't be merged together:

1. **Per-stack fallback**: Attempts to merge stacks individually to identify which conflict
2. **Binary search**: Finds the largest subset of stacks that can merge successfully
3. **Partial consolidation**: Creates PR for working subset, reports excluded stacks

### Worktree-Based Testing

All multi-stack operations happen in temporary worktrees:
- Main repository state is never modified during testing
- Merge feasibility is validated before any GitHub operations
- Local CI can run on combined code before creating PRs

## Wait Behavior

Different commands have different default wait behavior:

| Command | Default | Behavior |
|---------|---------|----------|
| `merge next` | `--wait=false` | Fire-and-forget: enables automerge and returns immediately |
| `merge drain` | Always waits | Waits for each PR to merge before proceeding to next |
| `merge ship` | `--wait=true` | Waits for consolidation PR to merge, then cleans up |

### Fire-and-Forget (`merge next`)

By default, `merge next` returns immediately after enabling GitHub automerge:

```bash
stackit merge next  # Returns in <1 second
```

This enables a workflow where you run `merge next` repeatedly as PRs become ready, without waiting for CI.

Use `--wait` to block until the merge completes:

```bash
stackit merge next --wait
```

### Wait Mode (`merge ship`)

By default, `merge ship` waits for the consolidation PR to merge:

```bash
stackit merge ship  # Waits for CI + merge, then cleans up
```

Use `--wait=false` to return immediately after creating the PR:

```bash
stackit merge ship --wait=false  # Fire-and-forget
```

When waiting, the command polls GitHub until:
- CI checks pass
- PR is merged
- Timeout is reached (default: 10 minutes)

## Shippability Analysis

Stackit analyzes each stack's readiness to ship:

| Status | Meaning |
|--------|---------|
| `Shippable` | Ready to merge (approved, CI passing) |
| `Pending` | Waiting on CI or review |
| `Blocked` | CI failed or changes requested |
| `Incomplete` | Missing PRs or has drafts |

Access via the ship dashboard or programmatically through the shippable package.

## Ship Dashboard

Interactive TUI for managing multiple stacks:

```bash
stackit dashboard ship
```

Features:
- View all stacks and their shippability status
- Select multiple stacks for batch shipping
- Pre-merge combination analysis
- Visual navigation and selection

## PR Cleanup

After consolidation, Stackit automatically:
- Closes individual PRs
- Adds footer linking to consolidation PR
- Records who performed the consolidation
- Updates branch metadata

Footer example:
```markdown
---
This PR was shipped as part of [#123](link) by @username
```

## Configuration

| Key | Default | Description |
|-----|---------|-------------|
| `stackit.merge.method` | (prompted) | GitHub merge method: `squash`, `merge`, or `rebase` |
| `stackit.ci.command` | `""` | Local CI command to run before consolidation |
| `stackit.ci.timeout` | `600` | CI command timeout in seconds |

## Command Reference

### `stackit merge`

The interactive merge wizard requires a TTY. Use `merge next` or `merge ship` for non-interactive operation.

Press **Space** to select stacks in merge order, then **Enter** to review the
plan. Confirm the plan to start the merge. Press **b** at stack selection or
confirmation to return to the previous step. Use `--dry-run` to preview the plan.

| Flag | Description |
|------|-------------|
| `--dry-run` | Show merge plan without executing |
| `--yes`, `-y` | Skip prompts and route to `merge next` non-interactively |
| `--force` | Skip validation checks (draft PRs, failing CI) |
| `--wait` | Wait for merge to complete (default: fire-and-forget) |
| `--scope` | Pre-select scope to merge (skips scope prompt) |
| `--branch` | Pre-select target branch to merge from (skips branch prompt) |

**Mutual exclusions:** `--scope`/`--branch`

### `stackit merge status`

Show GitHub PR readiness and local stack status. See
[Merge Status View](#merge-status-view).

| Flag | Description |
|------|-------------|
| `--all` | Show all team members' stacks (default: whole stacks containing your PRs or unpublished work) |
| `--json` | Machine-readable output; the shape is described in the README's Automation & CI section |

### `stackit merge next`

Merge the bottom-most ready PR in the stack.

| Flag | Description |
|------|-------------|
| `--dry-run` | Show merge plan without executing |
| `--yes`, `-y` | Skip confirmation prompt |
| `--force` | Skip validation checks (draft PRs, failing CI) |
| `--wait` | Wait for merge to complete (default: false) |
| `--method` | Merge method: `squash`, `merge`, or `rebase` (uses config if not specified) |
| `--branch` | Target branch to merge from (default: current branch) |
| `--scope` | Merge the next PR within the specified scope |

### `stackit merge drain`

Merge all PRs in the stack bottom-up, waiting for each to complete.

| Flag | Description |
|------|-------------|
| `--dry-run` | Show merge plan without executing |
| `--yes`, `-y` | Skip confirmation prompt |
| `--force` | Skip validation checks (draft PRs, failing CI) |
| `--method` | Merge method: `squash`, `merge`, or `rebase` (uses config if not specified) |
| `--branch` | Target branch to merge from (default: current branch) |
| `--scope` | Merge PRs within the specified scope |
| `--count` | Maximum number of PRs to drain (0 = all) |

### `stackit merge ship`

Consolidate stack(s) into a single PR. Alias: `stackit merge squash`.

| Flag | Description |
|------|-------------|
| `--dry-run` | Show merge plan without executing |
| `--yes`, `-y` | Skip confirmation prompt |
| `--force` | Skip validation checks (draft PRs, failing CI) |
| `--wait` | Wait for merge to complete (default: true) |
| `--method` | Merge method: `squash`, `merge`, or `rebase` (uses config if not specified) |
| `--scope` | Consolidate all branches within the specified scope |
| `--branch` | Target branch to merge from (default: current branch) |
| `--stacks` | Combine comma-separated stack roots. Use `--stacks=` for all eligible stacks. |
| `--skip-local-ci` | Skip local CI validation for multi-stack merge |

**Mutual exclusions:** `--scope`/`--branch`, `--stacks`/`--scope`, `--stacks`/`--branch`, `--stacks`/`--force`

## Implementation

### Core Files

```
internal/actions/merge/
├── merge.go               # Main action entry point (Action function)
├── plan.go                # Merge planning, strategy types, plan building
├── consolidate.go         # Single-stack consolidation (octopus merge)
├── execute.go             # Merge execution orchestration
├── execute_steps.go       # Individual step execution (CI wait, PR base update, consolidation)
├── merge_pr.go            # Single-PR merge (MergePR: direct → automerge → poll), node ID lookup, automerge enabling
├── drain.go               # Drain loop: lock, merge bottom PR, post-merge sync, publish restacked branches
├── post_merge_sync.go     # PostMergeSync: checkout trunk + sync, never entering the conflict workflow
├── progress.go            # ProgressEvent/ProgressHandler for MergePR and Drain (rendered by the CLI)
├── handler.go             # Event handler interfaces for progress reporting
├── helpers.go             # Merge method resolution, CI estimation, error classification
├── interactive.go         # Interactive prompt interfaces for TUI
├── wizard.go              # Interactive wizard logic
├── cleanup.go             # Post-merge PR cleanup
├── ci_waiter.go           # CI polling logic
├── pr_generator.go        # PR title/body generation for consolidation PRs
├── worktree.go            # Worktree-based merge operations
├── multistack.go          # Multi-stack consolidation orchestration
├── multistack_worktree.go # Worktree-based merge testing for multi-stack
├── multistack_ci.go       # Local CI for multi-stack validation
├── multistack_discover.go # Wrappers over stackview.DiscoverStacks (discovery lives in internal/actions/stackview)
├── multistack_pr.go       # PR creation for multi-stack consolidation
└── multistack_types.go    # Types for multi-stack operations

internal/cli/stack/merge/
├── next.go / drain.go / ship.go  # Flag parsing, plan rendering, confirmation prompts
└── progress.go                   # progressRenderer: renders merge ProgressEvents to the terminal
```

### Key Types

```go
// Merge strategies (internal/actions/merge/plan.go)
type Strategy string
const (
    StrategyBottomUp Strategy = "bottom-up"
    StrategyShip     Strategy = "ship"
)

// Merge plan - created before execution
type Plan struct {
    Strategy        Strategy
    CurrentBranch   string
    BranchesToMerge []BranchMergeInfo
    UpstackBranches []string
    Steps           []PlanStep
    Warnings        []string
    Infos           []string
}

// Single-PR merge result (internal/actions/merge/merge_pr.go)
type MergePROutcome int
const (
    MergePRMerged           MergePROutcome = iota // merged directly or after waiting
    MergePRAutomergeEnabled                       // fire-and-forget
)

// Progress reporting for MergePR and Drain (internal/actions/merge/progress.go).
// Adapters implement ProgressHandler and render the typed events
// (PRMergedEvent, PRAutomergeEnabledEvent, DrainPRStartedEvent, ...).
type ProgressHandler interface {
    OnProgress(event ProgressEvent)
}

// Shippability status (internal/shippable/types.go)
type Status string
const (
    StatusShippable  Status = "shippable"
    StatusPending    Status = "pending"
    StatusBlocked    Status = "blocked"
    StatusIncomplete Status = "incomplete"
)
```

### Flow: Bottom-Up Merge

```
merge next
  → CreateMergePlan(StrategyBottomUp)
  → Select bottom-most PR from plan
  → MergePR() (GetPRNodeID → orchestrateMerge: direct merge → automerge → poll fallback)
  → Return immediately (or wait if --wait, then PostMergeSync())

[GitHub merges PR when CI passes]

merge next (again)
  → CreateMergePlan(StrategyBottomUp)
  → Find next unmerged PR
  → MergePR()
  → ...
```

### Flow: Drain

```
merge drain (CLI: plan, render, confirm, resolve merge method)
  → Drain()
    → SetLocked(LockReasonDraining) (unlocked on return)
    → loop until drained or --count reached:
      → CreateMergePlan(StrategyBottomUp) (re-plan each iteration)
      → MergePR(Wait: true)
      → PostMergeSync(RestackScope: remaining) (conflict → hard error)
      → pushDrainedBranches() (submit UpdateOnly/NoEdit)
```

### Flow: Consolidation

```
merge ship
  → CollectMergeBranches()
  → BuildMergePlan(StrategyShip)
  → Action()
    → Execute()
      → ConsolidateMergeExecutor.Execute()
        → preValidateStack()
        → createMergeBranch() (octopus merge)
        → createConsolidationPR()
        → waitForConsolidationMerge() (if --wait)
        → lockAndNotifyIndividualPRs() → lockAndMarkConsolidating()
```

### Flow: Multi-Stack Consolidation

```
merge ship --stacks a,b,c
  → DiscoverStacks()
  → ExecuteMultiStack()
    → NewMultiStackWorktreeExecutor(...).ExecuteInWorktree()
    → Test global merge feasibility
    → If fails: binary search for working subset
    → Run local CI (unless --skip-local-ci)
    → Create consolidation PR
    → lockAndNotifyMultiStackPRs() → lockAndMarkConsolidating()
```

## Why This Matters

Traditional stacked PR workflows suffer from:

1. **Merge cascades**: Merging bottom PR requires rebasing all children
2. **CI thrashing**: Each rebase triggers new CI runs
3. **Coordination overhead**: Multiple PRs must be merged in sequence

Stackit's consolidation approach:

1. **Atomic shipping**: All changes land in one merge commit
2. **Single CI run**: Consolidation branch runs CI once
3. **No rebasing**: Individual branches don't need updates
4. **Multi-stack batching**: Ship hours of work in one operation

## Best Practices

1. **Use consolidation for stacks of 3+**: Reduces merge overhead significantly
2. **Run local CI before consolidation**: Catches issues before creating PRs
3. **Use `merge next` for incremental shipping**: Fire-and-forget as PRs get approved
4. **Use `merge drain` for full stack teardown**: Merges everything in one command
5. **Leverage multi-stack consolidation**: Ship related work together
6. **Configure merge method once**: Set `stackit.merge.method` to avoid prompts

## Troubleshooting

### CI Timeout

If CI takes longer than the default timeout (10 minutes), the merge command will fail with a timeout error. Workarounds:
- Use `merge ship --wait=false` (fire-and-forget) and run `stackit sync --restack` after the PR merges
- Use `merge next` without `--wait` for fire-and-forget behavior

### Automerge Not Enabled

If your repository doesn't have GitHub automerge enabled, you'll see an error like "auto-merge is not enabled for this repository". Solutions:
- Enable automerge in your repository settings (Settings → General → Allow auto-merge)
- Use `--wait` flag which falls back to polling + direct merge when automerge isn't available

### Merge Conflicts During Consolidation

If the octopus merge fails due to conflicts between branches:
- Resolve conflicts in the individual branches first
- Push the fixed branches
- Re-run the merge command

### PR Already Merged Externally

If a PR is merged outside of stackit while a merge operation is in progress:
- The merge command will detect this and skip the already-merged PR
- Run `stackit sync --restack` to clean up and update your stack

### Fire-and-Forget Cleanup

After using `merge ship --wait=false`, clean up by running:
```bash
stackit sync --restack
```

This will pull merged changes, delete merged branches, and restack remaining branches.
