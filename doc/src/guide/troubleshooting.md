---
icon: material/help-circle
title: Troubleshooting Stackit
description: Solutions to common stackit issues including merge conflicts, detached HEAD, failed restacks, permission errors, and recovery commands.
---

# Troubleshooting

Common issues and their solutions.

## "Branch not tracked by stackit"

If you see this error, the branch wasn't created with $$stackit create$$.

**Solution**: Manually track it:

```bash
stackit track
```

## Merge conflicts during restack

When $$stackit restack$$ encounters conflicts:

1. Resolve the conflicts in your editor
2. Stage the resolved files:
   ```bash
   git add .
   ```
3. Continue the restack:
   ```bash
   stackit continue
   ```

**Alternative**: Abort and try a different approach:

```bash
stackit abort
```

## Recovering from a failed operation

Run recovery commands in the checkout where you started the operation.
Each worktree has its own snapshots, but restoring branches can affect
other checkouts.

**If a restack is still in progress**, use `stackit abort`. Stackit checks
whether it can restore the affected branches before canceling Git's rebase.
If a file blocks the restore, save it outside the affected checkout and
retry `stackit abort`. If another commit landed on the branch, resolve the
conflict and run `stackit continue` to keep the restack. Review `git diff --cached`
in any sibling checkout that had edits before committing there.

If you already ran `git rebase --abort`, Stackit may still need to roll
back earlier steps. Save any new tracked edits with `git stash` before
retrying `stackit abort`. Even `--force` leaves those edits in place.

If Git reapplies an autostash during abort, Stackit tries to return to
the original branch before asking you to save those edits. Stash them,
retry `stackit abort`, then reapply the stash. If you commit the edits
instead, Stackit refuses a retry that would remove your new commit.

A submodule
checked out at a different commit alone won't block rollback. A staged
submodule update still counts as a change to the parent repository.

**If the operation finished**, save your current edits and run `stackit undo`
to choose a snapshot. Stackit can refuse an older snapshot if another
checkout changed a branch or its metadata, or if restoring a detached
worktree's anchor would leave it unregistered. Choose a snapshot taken
after that change or undo your local edit manually.

## Interrupted worktree attachment

Retry `stackit worktree attach <branch>` with the original `--name` if you
used one. If Stackit reports missing or changed tracked files, run
`git status` in the affected checkout. Save your drafts elsewhere before
restoring any paths. The following command discards staged and unstaged
changes to the specified file.

```bash
git restore --source=HEAD --staged --worktree -- <path>
```

Retry the attachment from the original checkout. When Stackit resumes an
attachment, it skips warm starts and post-create hooks. Check your local
setup before continuing.

## Worktree anchor has no registration

Undoing a detach in v0.32.0 could restore a hidden anchor without its
registration. Let any active attach or repair finish. From the main
checkout, use the exact anchor name in the error.

```bash
git worktree list
stackit worktree repair <anchor>
```

Repair without a target skips unregistered anchors. If targeted repair
finds no checkout, check for a moved or missing directory first. If you
need a new checkout, choose an unused path and retry the repair.

```bash
git worktree add <unused-path> <anchor>
stackit worktree repair <anchor>
```

## Stack is out of sync with remote

If your local stack diverged from remote (e.g., after force-pushes by collaborators):

**Solution**: Sync with remote:

```bash
stackit sync
```

This updates trunk and restacks reparented branches. [Sync and rebase the whole stack](../workflows/restack.md) with `stackit sync --restack`.

## PR base branch is wrong on GitHub

If a PR's base branch is pointing to the wrong parent:

**Solution**: Update all PRs in the stack:

```bash
stackit submit --stack
```

This updates all PRs with correct base branches.

## "Cannot modify frozen/locked branch"

Frozen or locked branches are protected from modification.

**Solution**: Unfreeze or unlock the branch:

```bash
# For locally frozen branches
stackit unfreeze <branch>

# For shared locked branches
stackit unlock <branch>
```

!!! warning
    Only unlock shared branches if you're authorized to modify them.

## Detached HEAD state

If you end up in a detached HEAD state:

**Solution**: Return to a tracked branch:

```bash
stackit checkout <branch-name>
```

Or return to trunk:

```bash
stackit main
```

## Missing GitHub CLI (`gh`)

Stackit requires the GitHub CLI for PR operations.

**Solution**: Install the GitHub CLI:

=== "macOS"

    ```bash
    brew install gh
    ```

=== "Linux"

    ```bash
    # See: https://github.com/cli/cli/blob/trunk/docs/install_linux.md
    ```

Then authenticate:

```bash
gh auth login
```

## Permission errors when pushing

If you get permission errors when running $$stackit submit$$:

**Solution**: Check your GitHub authentication:

```bash
gh auth status
```

If needed, re-authenticate:

```bash
gh auth login
```

## Worktree already exists

If [attachment was interrupted](#interrupted-worktree-attachment), retry
it with the original arguments. For a registered worktree, open the
existing checkout to inspect it before deciding whether to
[remove it](../worktrees/management.md#removing-a-worktree).

```bash
# With shell integration
stackit worktree open <stack-name>

# Without shell integration
cd $(stackit worktree open <stack-name>)
```

## Doctor command

For a comprehensive diagnosis of common issues:

```bash
stackit doctor
```

This checks for:

- Git version compatibility
- GitHub CLI installation and authentication
- Repository initialization
- Metadata integrity
- Common configuration issues

## Getting more help

If you're still stuck:

1. **Check the FAQ**: [community/faq.md](../community/faq.md)
2. **Enable debug mode**: Run commands with `--debug` for detailed output
3. **View debug information**: Run $$stackit debug$$ to see recent command history
4. **File an issue**: [github.com/getstackit/stackit/issues](https://github.com/getstackit/stackit/issues)

## Debug mode

For detailed diagnostic output, use the `--debug` flag:

```bash
stackit --debug restack
```

This shows:

- Git commands being executed
- Metadata operations
- Decision-making logic
- Error details

## Next steps

- [View all CLI commands →](../cli/reference.md)
- [Check the FAQ →](../community/faq.md)
- [Workflows →](../workflows/index.md)
