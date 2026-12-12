---
title: Stackit – Stacked Pull Requests for GitHub
description: Create stacked pull requests on GitHub from your terminal. Stackit tracks Git branch dependencies, rebases child branches and submits a whole stack in one command.
hide: [navigation, toc]
---

<div class="landing" markdown>
<div class="lead" markdown>
<div markdown>

<span class="eyebrow">Open source Git CLI</span>

# Stacked pull requests for GitHub

Break a big change into small PRs. Stackit tracks how your Git branches fit together, rebases them after edits, and submits the whole stack from your terminal.

[Get started :octicons-arrow-right-16:](start/index.md){ .md-button .md-button--primary data-umami-event="quickstart" }
[:simple-github: View on GitHub](https://github.com/getstackit/stackit){ .md-button }

```bash
brew install getstackit/tap/stackit
```

[Installation and shell setup](start/install.md) · [CLI reference](cli/index.md)

</div>
<div class="cinema">
  <div class="chooser" role="group" aria-label="Terminal examples" hidden>
    <button type="button" data-scene="create" aria-pressed="false">Create</button>
    <button type="button" data-scene="review" aria-pressed="false">Modify</button>
    <button type="button" data-scene="preview" aria-pressed="true">Submit</button>
  </div>
  <video controls muted playsinline preload="none" width="800" height="600" aria-label="Preview two stacked pull requests"
    poster="assets/demos/preview.png" src="assets/demos/preview.mp4"></video>
</div>
</div>

## What is stacking?

A stack is a set of branches that build on each other. Instead of reviewing one checkout feature in a single diff, a teammate can review each change against the branch just below it.

<ol class="pr-chain" aria-label="Three pull requests in a checkout stack">
  <li><code>cart-model</code><span>Define a cart and its items</span><small>Base · main</small></li>
  <li><code>cart-api</code><span>Expose the cart through an API</span><small>Base · cart-model</small></li>
  <li><code>cart-ui</code><span>Show the cart at checkout</span><small>Base · cart-api</small></li>
</ol>

[Explore stacks and parent branches →](guide/concepts.md)

<div class="paths" markdown>
<div markdown>

## Change a parent PR

If the API needs another field, edit it and run $$stackit modify$$. Stackit rebases the UI on the updated API. Use `stackit absorb` to distribute fixes across several branches.

[Address review feedback →](workflows/daily.md)

</div>
<div markdown>

## Work in parallel

Use Git worktrees to keep two stacks open in separate directories. Give Claude Code or Codex its own checkout while you work on yours.

[Parallel worktrees](worktrees/agents.md) · [Agent setup →](integrations/claude.md)

</div>
<div markdown>

## Review on GitHub

Your teammates can review regular GitHub PRs without installing Stackit. Each PR targets its parent, so reviewers see the changes that belong to that layer.

[GitHub stacks](integrations/github-stacks.md) · [Team workflows](workflows/collaboration.md)

</div>
</div>

Already have a stack? [Track your branches](start/migrate.md) or compare Stackit with [Graphite](guide/graphite.md) and [GitHub CLI stacks](guide/github-cli.md).

## Quick start

Try two branches and a submission preview in a disposable repository. You can finish the tutorial without pushing a commit.

```bash
brew install getstackit/tap/stackit
```

[Create your first stack :octicons-arrow-right-16:](start/index.md){ .md-button .md-button--primary data-umami-event="quickstart" }
[Troubleshooting](guide/troubleshooting.md){ .md-button }

</div>
