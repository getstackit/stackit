# Worktrees

Worktrees allow you to work on multiple stacks in parallel, each in its own directory.

All Stackit-managed worktrees are registered to hidden `worktree-anchor` branches. The worktree name is just the user-facing container; real branches always live under the anchor.

If you already have managed worktrees from before hidden anchors were introduced, run `stackit worktree list` after upgrading. Any entries marked `legacy` or `repair` can be migrated in place with `stackit worktree repair` or `stackit worktree repair <name>`.

## Quick Reference

| Command | Description |
|:---|:---|
| `stackit worktree create <name>` | Create a new worktree with a fresh anchor branch |
| `stackit worktree attach <branch>` | Create a worktree for an existing stack |
| `stackit worktree list` | List all managed worktrees |
| `stackit worktree open [name]` | Search managed worktrees or open one directly |
| `stackit worktree remove <name>` | Remove an empty worktree and delete its hidden anchor |
| `stackit worktree detach <name>` | Remove worktree but keep branches |
| `stackit worktree prune` | Clean up empty/stale worktrees |
| `stackit worktree run -- <cmd>` | Create a generated worktree and run a tool inside it |
| `stackit worktree repair [name]` | Repair stale or legacy worktree registrations |

**Alias:** `wt` is a short alias for `worktree` (e.g., `stackit wt list`).

---

## Overview

Git worktrees let you check out multiple branches simultaneously in separate directories. Stackit manages worktrees to give each stack its own isolated workspace.

**Key concepts:**

- **Anchor branch**: A hidden marker branch that owns a managed worktree. Real stack branches are parented under this anchor.
- **Main repo**: Your original repository checkout.
- **Worktree**: A secondary checkout in a separate directory.

**Default location:** Worktrees are created in a sibling directory named `{repo}-stacks/`. For example, if your repo is at `~/projects/myapp`, worktrees go to `~/projects/myapp-stacks/`.

### Ownership and reconciliation

Branch-scoped content operations — including `create`, `modify`, `absorb`,
`fold`, `squash`, `split`, `move`, and `reorder` — must run in the worktree
that owns the stack. This ensures an edit is made in the working tree the user
is actually viewing.

`sync` and `restack` are whole-repository reconcilers and may run from any
worktree. They never check out a foreign branch. Before either moves a ref,
Stackit inspects every physical checkout: a clean holder is reset to the new
ref, while a dirty or uninspectable holder (and its descendants) is held back
and reported. This applies to ordinary Git worktrees too, not only worktrees
registered with Stackit.

---

## Warm starts

A new worktree is normally a fresh checkout. To make agent worktrees ready
without copying every ignored file, add a repository-root `.worktreeinclude`
file. Its patterns use `.gitignore` syntax and select from files Git already
classifies as ignored:

```gitignore
# Local configuration needed by every agent worktree
.env
.env.local

# Reuse selected build inputs and dependency caches
node_modules/
.turbo/
```

Stackit copies matching regular files from the main repository into each new
managed worktree created by `wt create`, `wt attach`, `wt run`, or `create -w`.
The copy happens before `post-worktree-create` hooks, so setup hooks can use
the warmed files immediately.

Safety rules:

- A pattern cannot copy a tracked file: it must also be ignored by Git.
- Existing files in the destination are never overwritten.
- Symlinks and non-regular files are skipped.
- A file that cannot be placed — because a tracked file already occupies a
  directory name its path needs — is reported and skipped. The rest of the warm
  start still runs, and the worktree is still created.
- A symlinked parent directory in the destination aborts worktree creation and
  rolls it back. `.worktreeinclude` is project-controlled, so this is the path
  by which a warm start could be steered into writing outside the worktree.

Treat `.worktreeinclude` as an explicit local-data allowlist. In particular,
include secrets only when every managed worktree is allowed to receive them.

### Commits made directly on an anchor

If you commit on a new worktree anchor and then create a stack branch,
sync can retire the worktree after it verifies that a child containing
that anchor landed on trunk. A squash or rebase can change commit IDs.
In that case Stackit saves the original anchor tip under
`refs/stackit/retired-anchors/` before cleanup. List saved tips with
`git for-each-ref refs/stackit/retired-anchors/`. Recover one with
`git branch <name> <saved-ref>`.

A merged PR status alone cannot establish that the current local commits
landed. Sync keeps an unverified anchor and the branch that still protects
it. If a previous sync already removed the branch, create a rescue branch
at the anchor commit reported in the warning, then retry.

If you make another commit on the anchor after creating a child, sync can
verify and clean up the landed child independently. It keeps the managed
worktree and its local anchor commits. If the child is checked out there,
sync from the main checkout switches that worktree back to its anchor. Run
`stackit create <branch>` inside the kept worktree to continue your work.

### Warm-started files are not backed up

Automatic sync cleanup keeps a linked checkout or empty managed worktree
if it contains ignored files. This includes warm-started files such as
`.env` and generated build artifacts. Move files you want to keep outside the
checkout and clear disposable artifacts before retrying sync.

When ignored files block branch cleanup, sync shows up to three top-level
entries. To review the full list, run `git -C <path> status --short --ignored -uall`.
If all ignored files are disposable and the managed worktree still has branches,
run `st worktree detach <name>` from the main checkout, then `st sync`.
Detach keeps the branches so sync can decide which ones have landed.

Git does not back up ignored files.
`worktree remove` and `worktree prune` delete the worktree directory and
everything in it, including every warm-started file — a `.env` you edited in
that worktree is gone with it, with no Git history to recover it from.

`worktree detach` removes the worktree while keeping its branches, but it also
removes the directory. If a warm-started file has diverged from the copy in
your main repository and you want to keep it, copy it out first.

---

## Commands

### `worktree create` - Start a new stack in a worktree

Creates a fresh worktree with an empty anchor branch. Use this when starting new work that you want isolated from your main checkout.

```bash
stackit worktree create my-feature
# Creates:
#   - Anchor branch: {pattern}-my-feature-wt (at trunk HEAD)
#   - Worktree at: ../myapp-stacks/my-feature/
```

**Options:**
- `--scope <name>`: Set a scope (Jira ticket, Linear ID) on the anchor branch
- `--no-open`: Don't auto-cd to the new worktree

**Workflow:**
```bash
stackit wt create auth-refactor
# Now in ../myapp-stacks/auth-refactor/
stackit create api-changes -m "refactor: update auth API"
stackit create ui-updates -m "feat: new login UI"
```

### Dependent worktrees

Start a checkout at the committed tip of a local Stackit branch. You can
leave that branch checked out in another worktree.

```bash
stackit wt create frontend --from api-implementation
stackit wt run --name tests --from frontend-implementation -- codex
stackit wt list --tree
stackit wt list --needs-attention --json
```

Commit the API changes first. Staged and unstaged changes stay in the source
checkout. Each worktree owns its own branches and can have several dependents.
For a new stack, the first PR targets the named source branch.

The hidden anchor records the upstream name and the commit the worktree
started from. A Stackit rename updates the name. When the upstream advances
or is rewritten, open the dependent worktree and run `stackit restack`.
For a chain of worktrees, `stackit restack --all-stacks` or
`stackit sync --restack --all-stacks` processes sources before their
dependents. If dependencies form a cycle, those stacks and their
dependents are held while unrelated stacks proceed. Run `stackit worktree list --tree`
to inspect the sources. The recorded commit keeps inherited
changes out of the replay. After the source lands, restack the dependents
onto trunk before running sync again to clean up the source.

`wt list --json` adds a `dependency` object with the source branch, its
owning worktree when available, the recorded base, the current tip and
`needs_restack`. If the branch was removed or renamed outside Stackit,
restore the missing local branch before restacking its dependents. Other
stacks can still restack while the source is missing. Stackit refuses to delete
a source branch while another worktree still depends on it. This includes
untracking the source, popping it or folding it into another branch. When
splitting by hunk, keep the original name on one of the split branches.

### `worktree run` - Start a tool in a generated worktree

Creates a fresh worktree with a generated name, then runs a command with that
worktree as its working directory. When the command exits, your original shell
stays in its original directory.

```bash
stackit worktree run -- claude
stackit wt run -- codex
```

The worktree starts on a hidden anchor branch at trunk or the branch chosen with `--from`. The first
`stackit create` run inside the worktree creates the first real branch under
that anchor, so the stack remains rooted in the generated worktree.

**Options:**
- `--name <name>`: Use an explicit worktree name instead of generating one
- `--scope <name>`: Set a scope on the anchor branch

**When to use:**
- You want to start Claude Code, Codex, or another tool in an isolated workspace
- You do not want to choose a worktree name up front
- You want the first `stackit create` from that tool session to define the stack root under the generated anchor

### `create -w` - Start the first real branch in a worktree

`stackit create ... -w` creates the first real branch and commit as usual, then creates a hidden anchor at trunk, reparents the new branch under that anchor, and opens the worktree on the real branch.

```bash
stackit create payments -m "feat: start payments" -w
# Creates:
#   - Anchor branch: {pattern}-payments-wt (hidden)
#   - Real branch: {pattern}-payments
#   - Worktree at: ../myapp-stacks/payments/
```

### `worktree attach` - Move existing stack to a worktree

Creates a worktree for a stack that already exists in your main repo. Stackit inserts a hidden anchor above the existing stack root, then checks the worktree out on the original stack root branch.

```bash
# You have a stack: main -> feature -> tests
stackit worktree attach feature
# Creates worktree at: ../myapp-stacks/feature/
# Main repo switches to trunk
```

**Options:**
- `--name <name>`: Custom worktree name (defaults to stack root name)
- `--no-open`: Don't auto-cd to the new worktree

If an attachment is interrupted, retry with the original branch and worktree
name. If the checkout has missing or changed tracked files, run `git status` in
that checkout and save any drafts you want to keep. Restore the affected files
from `HEAD` with `git restore --source=HEAD --staged --worktree -- <path>`, then
retry the attachment.

**When to use:**
- You started work in the main repo but want to isolate it
- You want to work on a different stack without stashing/switching
- You fetched someone's stack with `stackit get` and want a dedicated workspace

### `worktree list` - Show all managed worktrees

```bash
stackit worktree list
stackit worktree list --json
stackit worktree list --needs-attention
```

Shows each worktree with:
- Name and anchor branch
- Root branch
- Path on disk
- Stack size (number of branches)
- Current branch in that worktree
- Dirty status (uncommitted changes)
- Registration health (`healthy`, `legacy`, `missing`, or repair-needed)
- Whether the worktree can be removed or detached

#### Foreground sessions

`wt run` records the command in the linked checkout's Git directory under
`<git-common-dir>/worktrees/`. You can read the session from any checkout
with `wt list`. The record disappears when Git removes the worktree. It
contains the executable name, a local session ID, process identity, start
time and any observed end time and exit code. It omits arguments and
environment variables. The listing shows session times independently of
the current branch count and dirty status.

| `session.state` in JSON | Meaning |
|---|---|
| `starting` | Stackit is preparing the checkout, including post-create hooks. |
| `running` | The foreground process still matches its PID and start time. |
| `exited` | Stackit collected an exit code, including nonzero codes. |
| `failed_to_start` | Stackit could not launch the command. |
| `interrupted` | A signal terminated the command or its process disappeared without a recorded exit. |
| `unknown` | Stackit could not verify the session record or process identity. |

Entries without a recorded session omit `session`. A running command might
be waiting for input. An exit code of zero can still leave work to review.
Stackit follows the direct child of `wt run`, so use a foreground command.
A tool that launches a background worker and immediately exits ends the
tracked session.

`wt list --needs-attention` includes changed or missing upstreams, interrupted, unknown and failed sessions,
nonzero exits, and successful exits with uncommitted changes. It also accepts
`--json`. Use `wt open <name>` to review the files and stack in place.

`sync` cleanup and `wt prune` skip starting, running, unknown and interrupted
sessions. After inspecting an interrupted checkout you can explicitly remove
or detach it under the usual safety rules. Even `--force` cannot remove or
detach a starting, running or unverifiable session. These safeguards apply
to Stackit cleanup. They do not lock Git or change stack ownership.

#### Ownership warnings

The listing also reports branches whose physical checkout does not match the
worktree that owns their stack, under `ownership_warnings` in `--json`. Four
kinds are emitted:

| Warning | Meaning |
|---------|---------|
| `branch X belongs to managed worktree Y (path) but is checked out at Z` | The stack's owner and the actual checkout disagree. |
| `branch X is checked out in unmanaged worktree Z` | A plain Git worktree holds a branch Stackit does not manage a worktree for. |
| `could not determine owner for branch X checked out at Z` | Ownership could not be resolved; treat the branch as unsafe to mutate until resolved. |
| `could not canonicalize ...` | A path could not be resolved to compare (broken symlink, permissions). |

Detached worktrees are skipped: Git's porcelain does not name a branch for them,
so ownership cannot be established without a much more expensive scan.

`sync` reports the same warnings. That is deliberate — divergence is worth
knowing about before it blocks a mutation, and `sync` is the command licensed to
touch every stack, so it reaches users who would never think to run `worktree
list`.

**Source**: `internal/actions/worktree/entry.go` (`OwnershipWarnings`).

### Comparing changes across worktrees

```bash
stackit wt conflicts
stackit wt conflicts frontend --json
stackit state --conflicts --json
```

The first command compares all managed checkouts. Pass one name to compare
just that checkout against the others. These checks are local and advisory.
They never block a submit or resolve a conflict.

Stackit compares the committed tip, index and working files, including
non-ignored untracked files. It examines distinct versions independently.
If a staged edit conflicts but an unstaged revision merges cleanly, the
report keeps the conflict. Inherited changes are excluded using the
worktree base and the pair's shared history.

- **Conflict** means Git could not automatically merge the versions.
- **Overlap** means both sides touched a path and Git could merge it.
- **Independent** pairs have no shared paths or detected conflicts. Git
  also checks for directory moves that affect new files under an old path.
- **Unknown** means the checkout was unavailable, changed during analysis
  or could not be compared. Git needs `merge-tree --write-tree` for merge
  analysis. Older Git versions can still use ordinary Stackit commands.

JSON includes a `conflicts` array of pairs, an `independent_pairs` count and
any `unknown` checkout reasons. Each pair names both worktrees, branches,
available sessions and per-file results. With a selector, `with` is the
selected worktree and `worktree` is its peer. Check the pair's `kind` and
`reason` before reading the files.

Only explicit comparisons build temporary indexes, trees and commits.
Stackit discards those temporary objects after the check. Git's normal
content filters and merge rules still apply.

### `worktree open` - Navigate to a worktree

```bash
stackit worktree open             # Search in a terminal
stackit worktree open my-feature  # Select by name
```

Press `/` to search, Enter to open the selection, or Esc to cancel.
In scripts, pass the worktree name or anchor branch.

With shell integration enabled, this changes your directory to the worktree. Without shell integration, it prints the path for use with `cd $(...)`.

### `worktree remove` - Delete a worktree

Removes the worktree directory and deletes its hidden anchor, but only when the worktree has no real child branches.

```bash
stackit worktree remove my-feature
```

**Options:**
- `--force`: Remove and discard uncommitted changes

**Use when:** The stack is fully merged or the worktree is otherwise empty. `--force` only discards dirty files; it does not delete real branches.

### `worktree detach` - Remove worktree, keep branches

Removes the worktree directory but preserves all stack branches in the main repo.

```bash
stackit worktree detach my-feature
```

Detach keeps each branch on its existing PR base, unregisters the worktree,
and deletes the hidden anchor. For a dependent worktree, the source chosen
with `--from` becomes the direct parent of the stack roots. Restore a missing
source branch before detaching a stack. A root that contains commits made
directly on the hidden anchor keeps those commits in its replay range after
detach.

**Options:**
- `--force`: Detach even with uncommitted changes

**Use when:**
- You want to continue work in the main repo instead
- You need to free up disk space but keep your branches
- You're done with the isolated workspace but not the code

### `worktree prune` - Clean up empty or stale worktrees

Removes worktrees that are empty (no stacked branches) or have missing directories.

```bash
stackit worktree prune
stackit worktree prune --dry-run  # Preview what would be removed
```

**Skips worktrees that:**
- Have a starting, running, interrupted or unverifiable session
- Have stacked branches
- Hold a Git commit on the anchor that no other local branch preserves
- Have uncommitted changes
- Are currently checked out
- Need repair before Stackit can safely reason about them

If you committed directly on the anchor, create a branch at that commit
before removing the worktree. Run `git branch saved-work HEAD` in the
worktree while the anchor is checked out. Even `remove --force` and
`detach --force` protect commits that exist only on the anchor.

### `worktree repair` - Fix stale or legacy registrations

Repairs managed worktree metadata when it no longer matches the anchored model.

```bash
stackit worktree repair           # Repair every stale or legacy registration
stackit worktree repair payments  # Repair one worktree by name
```

Repair can:
- Convert a legacy real-root registration into a hidden-anchor registration
- Move a stale registration back onto an existing anchor
- Remove registrations whose directories and anchor branches are both gone

---

## Undo History Is Per-Worktree

Undo snapshots live under the git directory (`<git-dir>/stackit/undo`), and a
linked worktree has its own. So `stackit undo` in a worktree lists only the
snapshots taken *in that worktree*, and `stackit abort` rolls back to the
snapshot the halted command recorded there.

That separation is deliberate rather than incidental. A snapshot taken by
`modify`, `create`, `absorb`, or `split` captures the uncommitted changes that
command was about to consume, and those changes belong to one physical working
tree. Sharing one undo stack across worktrees would let an undo in one checkout
restore another checkout's uncommitted work into it.

The practical consequence: run `undo` from the same worktree as the command you
want to undo. Snapshots are not visible from anywhere else, and the branch refs
a snapshot restores are repository-wide even though the snapshot itself is not.

See [metadata.md](metadata.md) ("Undo Snapshot Captures") for what a snapshot
holds and how the captures are anchored.

### Upgrade note for v0.32.0 users

Undo checks the current and saved parent chains before changing shared refs.
A commit or metadata edit in another checkout can make an older snapshot
unsafe. Removing or detaching a managed worktree can also invalidate snapshots
that would recreate its anchor without a registration. Pick a snapshot taken
after that activity or undo the local change manually. Switching a sibling
away from a branch can expose its commits to rollback.

Abort checks the rollback before canceling Git's rebase. It can reverse a
restack that updated a clean sibling checkout when the recorded branch and
metadata revisions still match. If an edit or an untracked file blocks the
restore, save it in the affected checkout and retry `stackit abort`. If
another commit has landed there, resolve the conflict and run
`stackit continue` to keep the restack.

If a sibling has edits when you run `stackit continue`, Stackit can move
its branch while leaving the index and files untouched. If a later conflict
stops the restack, `stackit abort` can reverse that move without changing
the edits. The same checkout must still hold the branch with the same
index and tracked files. If you keep the restack, inspect the staged diff
before committing in the sibling. It may reverse the resolved changes.

### Recover an anchor left by an old detach undo

In v0.32.0, undoing a detach could bring back a hidden anchor without its
registration. Edits now stop with “worktree anchor … has no registration”.
Let any active attach or repair finish first. From the main checkout, use the
exact anchor name in the error. Check `git worktree list` for moved or
missing checkouts before creating a new one.

```bash
stackit worktree repair <anchor>
# Only if repair reports no checkout, choose a new, unused path.
git worktree add <unused-path> <anchor>
stackit worktree repair <anchor>
# To keep the stack in the main repository, detach the recovered checkout.
stackit worktree detach <anchor>
```

Targeted repair registers only a linked checkout of the anchor itself.
Running repair without an argument leaves unregistered anchors alone.

## How Anchor Branches Work

When you create a worktree with `wt create`, Stackit creates an **anchor branch** — a special marker branch with no commits that connects your worktree's stack to trunk. Anchors are an implementation detail that you generally don't need to think about; Stackit handles them transparently.

### Anchors Are Hidden

Anchor branches are automatically hidden from most UI surfaces:

- **`stackit tree`** — Anchors are filtered out of the tree. A stack like `main → wt-anchor → feature` renders as `main → feature`.
- **Navigation (`up`, `down`, `top`, `bottom`)** — Navigation commands skip over anchors. Moving "down" from a feature branch in a worktree goes straight to trunk, not to the anchor.
- **`stackit submit`** — PR parent resolution skips anchors. A branch parented to an anchor will have its PR base set to trunk (or the nearest real ancestor), not the anchor branch.

### Anchors Cannot Be Modified

Anchor branches are protected from modification. You cannot `modify`, `squash`, `absorb`, or `checkout` an anchor directly. If you try to check out an anchor, Stackit will suggest using `stackit worktree open` instead.

### Worktree-Aware Checkout

When you check out a branch that lives in a different worktree, Stackit detects this and switches you to the correct worktree automatically (with shell integration enabled). Without shell integration, it prints the path and a fallback command:

```bash
# From main repo, checking out a branch in a worktree:
stackit checkout feature
# → "Switching to worktree for stack payments."
# → cd ../myapp-stacks/payments && stackit co feature
```

Similarly, checking out trunk or an untracked branch from within a worktree switches you back to the main repository.

---

## Stack Ownership

A stack is owned by the worktree its anchor belongs to. Commands that rewrite
history — `create`, `modify`, `absorb`, `fold`, `move`, `reorder`, `split`,
`squash`, `pluck`, `delete`, `track` — refuse to run from anywhere else:

```bash
# From the main repo, targeting a branch that lives in a worktree:
stackit modify --into payments-api
# → Error: branch payments-api belongs to worktree payments; run this command
#   from there: cd ../myapp-stacks/payments
```

The reverse is also enforced: from inside a managed worktree you cannot mutate
a branch that belongs to the main repository stack.

The rule exists because moving a branch ref is only half the operation — the
worktree holding that branch has to be reset to match. Doing that from a
different directory would leave the owning worktree's files out of sync with
its own ref.

`stackit worktree list` reports ownership divergence as warnings rather than
errors, so it stays usable for diagnosing a repository whose physical checkouts
no longer match Stackit's model:

```
Ownership warning: branch feature belongs to managed worktree payments (../myapp-stacks/payments) but is checked out at ../myapp-stacks/other
```

### Dirty Worktrees Are Held Back

`restack` and `sync` skip branches whose worktree has uncommitted tracked
changes, because the reset that follows the ref move would discard them:

- A dirty **managed** worktree holds a whole stack, so the entire stack is
  skipped.
- Any other worktree — including the main one — holds a single branch. That
  branch's descendants are held with it: a child cannot be rebased onto a
  parent revision that did not move.

```
Skipping stack rooted at wt-anchor-payments (worktree ../myapp-stacks/payments has uncommitted changes)
Skipping feature (worktree ../myapp-stacks/other has uncommitted changes; commit or stash them, then restack again)
```

Untracked files hold a branch back only when one occupies a path the incoming
commit also writes — that is the only case where the reset would destroy them.
An untracked file the commit does not touch is left alone and does not block
the restack. If the check cannot be performed, the branch is held as a
precaution. Commit or stash the changes and run the command again.

---

## Missing checkout directories

Stackit holds a branch and its descendants when Git lists the checkout at
a missing path. Stackit defers automatic worktree pruning across the repository
because pruning would invalidate a checkout that was moved. Run `git worktree list` and
check whether the directory moved before removing the registration. A moved
checkout can still contain uncommitted changes.

- If you moved the directory, run `git worktree repair <new-path>`.
- If you deleted it, run `git worktree remove <old-path>` to clear that entry.

Retry `stackit restack` or `stackit sync`. This also applies to a missing
checkout of trunk that prevents sync from updating it.

## Create vs Attach

| | `wt create` | `wt attach` |
|:---|:---|:---|
| **Starting point** | Fresh (from trunk) | Existing stack |
| **Anchor branch** | New empty marker branch | New empty marker branch above the stack root |
| **Main repo after** | Unchanged | Switches to trunk |
| **On detach** | Anchor deleted, children reparented | Anchor deleted, stack root reparented to the anchor's parent |

**Rule of thumb:**
- Use `create` when starting new work
- Use `attach` when moving existing work to a worktree

---

## Configuration

Configure worktree behavior in `.stackit.yaml` or via `stackit config`:

```yaml
# .stackit.yaml
worktree:
  basePath: "../my-stacks"  # Custom location (default: ../{repo}-stacks)
  autoClean: true           # Auto-remove clean, empty managed worktrees during sync
```

```bash
stackit config set worktree.basePath "../my-stacks"
stackit config set worktree.autoClean false
```

---

## Shell Integration

Enable shell integration to auto-cd when creating/opening worktrees:

```bash
# zsh (~/.zshrc)
eval "$(stackit shell zsh)"

# bash (~/.bashrc)
eval "$(stackit shell bash)"

# fish (~/.config/fish/config.fish)
stackit shell fish | source
```

Without shell integration, use command substitution:
```bash
cd $(stackit worktree open my-feature)
```

---

## Post-Create Hooks

Run commands automatically after Stackit creates a managed worktree:

```yaml
# .stackit.yaml
hooks:
  post-worktree-create:
    - npm install
    - cp .env.example .env
```

**Security:** First-time hooks require approval (defaults to "No"). Approvals are stored in git config. Hooks have a 60-second timeout.

Hooks also run for `stackit worktree run` before the requested command starts, so generated worktrees can install dependencies or copy environment files before an agent session begins.

---

## Common Workflows

### Start isolated feature work

```bash
stackit wt create payments
# In worktree now
stackit create api -m "feat: payment API"
stackit create ui -m "feat: checkout UI"
stackit submit
```

### Start an agent in a generated worktree

```bash
stackit wt run -- claude
# Claude starts inside a generated worktree rooted at a hidden anchor.
# When Claude creates the first branch with stackit create, that branch is
# parented under the generated anchor.
```

Use `--name` when you want a stable worktree name:
```bash
stackit wt run --name payments-agent -- codex
```

### Move in-progress work to worktree

```bash
# In main repo with stack: main -> auth -> tests
stackit wt attach auth
# Now in worktree, main repo is on trunk
```

### Finish and clean up

```bash
# After PRs merged
stackit sync           # Cleans up merged worktrees if autoClean=true
# Or manually:
stackit wt remove my-feature
```

Sync leaves the linked checkout it runs from in place, including when its
branch has already merged. Leave that worktree and run `stackit sync` from
the main checkout to finish cleanup.

### Keep branches, remove worktree

```bash
stackit wt detach my-feature
# Worktree gone, branches still in main repo
stackit checkout my-feature  # Continue in main repo
```

### Concurrent ownership changes

Content commands such as `create` and `modify` reserve ownership before
reading the stack graph. On systems with file locks these reservations are
shared across checkouts. `worktree attach`, `detach`, `repair`, `remove`
and `prune` need exclusive access across the repository. Commands that need
a reservation wait up to one minute for it. After one second, Stackit
prints a single notice to stderr unless you use `--quiet` or `--json`.
If the wait expires, retry after the active command finishes.
A nested command inside a Git hook
reports a conflict immediately so its parent can finish. Raw Git commands
and programs calling the Go engine directly do not participate.

The file `stackit-ownership.lock` in Git's common directory stays in place.
New files follow the permissions of Git's config in a shared repository.
If Stackit reports a permission error on an older lock file, ask its owner
to adjust its permissions in place to match the Git config. Always keep
the lock file at the same path to preserve the active reservation.

Closing the descriptor releases the reservation. Platforms without file
locks use an exclusive `stackit-ownership.lock.d` directory for all
reservations. After an abrupt exit, confirm that no command is active
before clearing a stale directory.

### Retrying an interrupted attachment

If attachment stopped after inserting the hidden anchor, repeat
`stackit wt attach <branch>` with the original `--name`, if given.
For a single stack under an unregistered anchor, Stackit can finish
registration using the matching Git checkout, or create the missing
checkout. It refuses ambiguous checkouts, mismatched paths and existing
unregistered directories. Recovery leaves files alone and skips warm
starts and post-create hooks. Review local setup before resuming work.

After an interrupted detach, retry detach if the anchor still exists.
If only a stale registration remains, run `stackit wt repair`.
