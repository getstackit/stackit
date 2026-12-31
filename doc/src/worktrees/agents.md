---
title: Git worktrees for parallel AI coding agents
description: Give Claude Code and Codex separate working directories, review their Git changes independently and clean up Stackit worktrees without losing local files.
---

# Run coding agents in parallel Git worktrees

Use two worktrees when the tasks can start independently from trunk.
For example, one agent can fix cart validation while another updates
checkout copy. If the second task needs the first one's new API, commit the API on a
tracked branch first. Then launch the second tool from that branch.

```bash
stackit wt run --name frontend --from api-implementation -- codex
stackit wt list --tree
```

The API branch stays in its own checkout. Only committed changes are shared.
The frontend's first PR targets the API branch. When the API changes,
run `stackit restack` in the frontend checkout. After the API lands, restack
again to move the frontend onto trunk. For several layers, restack each
dependent checkout in order, starting closest to trunk.

## Prepare the repository

Start from an initialized checkout with a current trunk. Install the agent
CLIs you plan to use and optionally [set up Stackit skills](../integrations/claude.md).
Check `.worktreeinclude` and any `post-worktree-create` hooks first.
Each worktree has its own files and index, but shares Git refs and local
machine permissions. Worktrees don't isolate secrets, ports or databases.

## Start one session per directory

In one terminal at your repository root, run

```bash
stackit worktree run --name cart-validation -- claude
```

In a second terminal at the same root, run

```bash
stackit worktree run --name checkout-copy -- codex
```

Each session starts on a hidden anchor based on trunk. Give each agent a
specific scope, such as this request for the validation session.

> Add a test for a negative cart quantity and fix validation. Run the cart
> tests. Use Stackit to create one branch for the test and one for the fix.
> Show me the diff and submission preview before pushing.

## Review each result

Check both sessions from any checkout.

```bash
stackit worktree list
stackit worktree list --needs-attention
```

The full list shows the foreground tool and its process status alongside
the branch count and local changes. The second command filters for
interrupted or unverifiable sessions, launch failures, nonzero exits and
successful exits with edits still on disk. Both commands accept `--json`.

If a tool stops unexpectedly, open its checkout to see what it left behind.
With [shell integration](shell-integration.md), run
`stackit worktree open cart-validation`. Otherwise change to the path the
command prints.

```bash
git status --short
stackit tree --stack
git diff --stat main...HEAD
stackit submit --stack --dry-run
```

Inspect uncommitted changes separately. Repeat for the other session, run
the relevant tests, and [submit each stack](../start/submit.md) from the
worktree that owns it.

## Check for conflicts

Before submitting, compare the committed changes and pending files in all
managed worktrees, or choose one to compare with its peers.

```bash
stackit wt conflicts
stackit wt conflicts cart-validation --json
stackit state --conflicts --json
```

`CONFLICT` means Git could not merge the changes automatically. `OVERLAP`
means both sides touched the path and Git could merge it. Review the
result for behavior changes even when Git can combine the edits.
If a checkout changes during the check or Git cannot analyze it, Stackit
reports `UNKNOWN`. Run the check again once work settles.

## Clean up

Stop the sessions and save any local files you need, including ignored files.
Preview `stackit worktree prune --dry-run` before pruning empty worktrees.
To keep an active stack while removing its directory, read
[the detach and removal rules](management.md#detaching-a-worktree).

## Hand off and resume work

Use an optional task reference with a foreground command. Only supply notes and
task references that are safe to store locally in Git's worktree directory.

```bash
stackit wt run --name api --task T-42 -- codex
stackit wt list --abandoned
stackit wt inspect api --conflicts --json
stackit wt handoff api -F notes.txt
stackit wt handoff api --json
```

Inspection reports commits on the managed branches, paths that differ from
the session's initial revision, index and working tree changes, untracked
files, local conflicts and interrupted Git operations. The commit list describes
the current stack. It cannot establish who authored a change. Use
`--conflicts` to include other checkouts. A handoff note survives until
replaced or the checkout is removed.

`--abandoned` selects failed or interrupted sessions with edits or stack
branches. Use `--needs-attention` for a wider review, including uncertain
owners. Claiming preserves the checkout and records the previous session ID.

```bash
stackit wt claim api --agent codex --pid "$worker_pid" --json
stackit wt claim api --pid "$worker_pid" --renew "$session_id"
stackit wt claim api --pid "$worker_pid" --release "$session_id"
```

An external worker may register an unowned checkout the same way. The default
PID belongs to the calling process, which can be a short-lived shell. Pass
the long-lived process explicitly when needed. Renewals timestamp activity.
A missed renewal never releases ownership. A release records successful
completion. A worker disappearing first is reported as interrupted.

## Wait for a scope

Launch workers from separate shells with `wt run --scope checkout`. Once
they have registered, use the same scope to inspect them together.

```bash
stackit wt list --scope checkout
stackit wt wait --scope checkout --timeout 30m --conflicts --json
stackit wt conflicts --scope checkout
```

Wait snapshots the current session IDs, including completed runs still in
that scope. Use a distinct scope for each batch if you want to exclude older
runs. Later arrivals are excluded. No daemon runs and the command never
starts, stops or retries a worker.

Exit code 0 means the sessions completed cleanly. Code 1 means work needs
attention, including nonzero exits and edits left behind. Code 2 means an
unknown or replaced session, timeout, empty selection or error. Optional
conflict analysis runs after completion and remains advisory.
