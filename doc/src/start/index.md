---
icon: material/rocket-launch
title: Your first stacked pull request
description: Try Stackit locally in a disposable Git repository. Create two dependent branches, inspect their changes and preview two GitHub pull requests without pushing.
---

# Try stacked pull requests locally

Build a shopping cart in two changes. Reviewers can check the API first, then
review just the UI that uses it. You'll preview both PRs without a remote or a GitHub account.

## 1. Install Stackit

You'll need Git 2.36+ and a configured Git author. On macOS or Linux with Homebrew, run

```bash
brew install getstackit/tap/stackit
```

See [installation and shell setup](install.md) for details.

## 2. Start a disposable repository

Run the blocks in order in the same Bash or Zsh session. The temporary directory
keeps these changes separate from your projects.

```bash
cd "$(mktemp -d)" && git init -b main cart-demo && cd cart-demo
git commit --allow-empty -m "Initial commit"
stackit init --trunk main --no-interactive
```

Stackit now knows that `main` is the base of your stack.

## 3. Create two dependent branches

```bash
echo 'GET /cart' > api.txt
git add api.txt
stackit create cart-api -m "Add cart API"
```

You're on `cart-api` with one commit. Keep working from this branch.

```bash
echo 'Show cart' > ui.txt
git add ui.txt
stackit create cart-ui -m "Show cart"
stackit tree
```

The filled circle marks your current branch. Each branch adds one line.

```text
◉ cart-ui
│  +1
│
◯ cart-api
│  +1
│
◯ main
```

<figure>
  <video controls muted playsinline preload="none" width="800" style="max-width:100%" aria-label="Create two branches from staged files and inspect the resulting stack."
    poster="../assets/demos/create.png" src="../assets/demos/create.mp4"></video>
  <figcaption>Create two branches from staged files and inspect the resulting stack.</figcaption>
</figure>

## 4. Preview both PRs

```bash
stackit submit --dry-run
```

Look for `Will submit (2)`. The first PR would add `api.txt` to `main`.
The second would target `cart-api`, so its diff would contain only `ui.txt`.
Nothing has left your machine.

[Try a review change](../workflows/daily.md#updating-after-code-review){ .md-button }
[Create a stack in your own repo](stack.md){ .md-button .md-button--primary data-umami-event="tutorial-next" }
