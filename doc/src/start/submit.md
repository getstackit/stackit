---
icon: material/upload
title: Create stacked pull requests on GitHub
description: Push your entire stack to GitHub and create PRs with one command. Learn about PR descriptions, updating PRs, and merging strategies.
---

# Submit your PRs

Use a repository with a GitHub remote and check authentication with `gh auth status`.
If you're in the local tutorial, switch to your own repository and [create a stack](stack.md) first.

## Submit the entire stack

Check the planned branches and bases before publishing. Run the second command when you're ready to push.

```bash
stackit submit --stack --dry-run
stackit submit --stack
```

This command:

1. Pushes all branches to GitHub
2. Creates PRs for each branch
3. Sets the correct base branch for each PR (child branches point to their parent)
4. Generates PR descriptions with stack context

<figure>
  <video controls muted playsinline preload="none" width="800" style="max-width:100%" aria-label="Preview the two pull requests from the top of the cart stack."
    poster="../../assets/demos/preview.png" src="../../assets/demos/preview.mp4"></video>
  <figcaption>Preview the two pull requests from the top of the cart stack.</figcaption>
</figure>

For the stack panel on GitHub, [configure native stack synchronization](../integrations/github-stacks.md).

## Submit options

### Submit from a specific branch

```bash
stackit submit --branch feature
```

This selects that branch and its ancestors. Add `--stack` to include its descendants.

### Submit as draft PRs

```bash
stackit submit --draft
```

### Submit up to the current branch

Plain `submit` includes the current branch and its ancestors. From `add-api`
it skips `add-logic`. From the tip of this two-branch stack it includes both.

```bash
stackit submit
```

For the full stack, use `--stack` or its shorthand alias.

```bash
stackit ss  # Equivalent to: stackit submit --stack
```

### Request auto-merge

To ask GitHub to merge eligible PRs once required reviews and checks pass, run

```bash
stackit submit --stack --merge-when-ready
```

Stackit requests auto-merge for every submitted PR targeting trunk, including
unchanged PRs. For example, if `cart-ui` targets `cart-api`, enabling auto-merge
on the UI would merge it into the API branch. Stackit skips it and warns you.
After the API lands, run `stackit sync --restack`, check the UI's new base
with `stackit submit --stack --dry-run`, then repeat the command above.

Check the warnings even when submission succeeds. GitHub can decline
auto-merge if the PR is already mergeable, has unstable checks, belongs
to a native GitHub Stack or the repository disables auto-merge. Stackit
leaves the PR open in these cases. Other errors can fail the command after
publishing the PRs. Once you've resolved the error, repeat the submission.

## Submission ordering

When submitting PRs, stackit optimizes for both speed and PR number ordering:

- **All new PRs**: When all branches in the submission need new PRs created, stackit submits them sequentially from bottom to top. This preserves PR number ordering so that PR #1 is the base of the stack.
- **Updating existing PRs**: When updating PRs that already exist, stackit submits in parallel for faster completion.
- **Mixed submissions**: If some PRs are new and some exist, the new ones are created sequentially while existing ones update in parallel.

The submit TUI shows progress for each branch as they're processed, indicating whether each PR is being created or updated.

## PR descriptions

Stackit generates PR descriptions that include:

- Your commit message
- Position in the stack
- Links to parent and child PRs
- Visual representation of the stack structure

You can customize the footer behavior with:

```bash
stackit config set submit.footer true
```

## Updating PRs

After making changes to your stack:

1. Make your changes and commit:
   ```bash
   git add internal/api.go  # Replace with the files you changed
   stackit modify
   ```

   `modify` automatically restacks descendants; follow any reported recovery
   steps if it stops on a conflict.

2. Update the PRs:
   ```bash
   stackit submit --stack
   ```

Stackit will update existing PRs instead of creating duplicates.

### Regenerate titles and descriptions

After changing commit messages or regrouping branches, replace existing PR text
with descriptions generated from the current commits:

```bash
stackit submit --regenerate
```

This overwrites titles and descriptions for the selected PRs even when their
branches have no new commits to push. One commit supplies its subject and body;
multiple commits use the oldest subject and a chronological list of subjects.
An empty generated description clears the old editable text. A locked PR keeps
its lock banner, and Stackit restores its generated stack sections afterwards.

Because it replaces text people may have written by hand, in a terminal
`--regenerate` shows the replacement text and asks before writing it. Scripts
and agents (`--no-interactive`, or no terminal attached) are not prompted.

Preview replacement text without saving it or updating PRs:

```bash
stackit submit --regenerate --dry-run
```

Add `--json` for structured previews, or use `--regenerate --edit` to edit the
regenerated text before submitting. Without `--regenerate`, existing text is
preserved. `--always` forces submission but does not regenerate text, and
`--force` controls Git push protection independently.

## Merge your stack

Once your PRs are approved, merge the entire stack:

### Interactive merge wizard

```bash
stackit merge
```

Launches an interactive wizard to guide you through merging options.

### Merge bottom PR, then restack

```bash
stackit merge next --wait
```

Waits for the bottom PR to merge, then restacks the remaining branches.
See [merge strategies](../workflows/merge.md#choose-one-merge-strategy)
for what happens when GitHub disables auto-merge.

### Consolidate and merge

```bash
stackit merge ship
```

Consolidates all branches into a single PR for atomic merging.

## Next steps

- [Compare merge strategies and preview the plan](../workflows/merge.md)

- [Workflows →](../workflows/index.md)
- [Understand core concepts →](../guide/concepts.md)
- [Explore the CLI reference →](../cli/reference.md)
