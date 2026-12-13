## Trunk branches

### trunk

Primary trunk branch

- **Type** `string`
- **Git key** `stackit.trunk`
- **Project path** `trunk`
- **Default** `main`

```bash
stackit config set trunk main
```

### trunks

Additional trunk branches (e.g., release branches)

- **Type** `string[]`
- **Git key** `stackit.trunks`
- **Project path** `trunks`
- **Default** `[]`

Personal and team entries are combined. Duplicate entries appear once.

```bash
stackit config set trunks.add develop
```

## Branch naming

### branch.pattern

Branch naming pattern

Placeholders: {username}, {date}, {message}, {scope}

- **Type** `string`
- **Git key** `stackit.branch.pattern`
- **Project path** `branch.pattern`
- **Default** `{username}/{date}/{message}`

```bash
stackit config set branch.pattern "{username}/{date}/{message}"
```

## Stack topology

### stack.shape

tree or linear (linear prevents forks below non-trunk branches)

- **Type** `string`
- **Git key** `stackit.stack.shape`
- **Project path** `stack.shape`
- **Default** `tree`
- **Options** `tree`, `linear`

```bash
stackit config set stack.shape tree
```

## PR submission

### submit.footer

Include navigation footer

- **Type** `bool`
- **Git key** `stackit.submit.footer`
- **Project path** `submit.footer`
- **Default** `true`

```bash
stackit config set submit.footer false
```

### submit.draft

Create as draft

- **Type** `bool`
- **Git key** `stackit.submit.draft`
- **Project path** `submit.draft`
- **Default** `false`

```bash
stackit config set submit.draft true
```

### submit.web

Open in browser: always, created, never

- **Type** `string`
- **Git key** `stackit.submit.web`
- **Project path** `submit.web`
- **Default** `never`
- **Options** `always`, `created`, `never`

```bash
stackit config set submit.web never
```

### submit.labels

Default labels

- **Type** `string[]`
- **Git key** `stackit.submit.labels`
- **Project path** `submit.labels`
- **Default** `[]`

Personal and team entries are combined. Duplicate entries appear once.

```bash
stackit config set submit.labels.add needs-review
```

### submit.reviewers

Default reviewers

- **Type** `string[]`
- **Git key** `stackit.submit.reviewers`
- **Project path** `submit.reviewers`
- **Default** `[]`

Personal and team entries are combined. Duplicate entries appear once.

```bash
stackit config set submit.reviewers.add teammate1
```

### submit.assignees

Default assignees

- **Type** `string[]`
- **Git key** `stackit.submit.assignees`
- **Project path** `submit.assignees`
- **Default** `[]`

Personal and team entries are combined. Duplicate entries appear once.

```bash
stackit config set submit.assignees.add octocat
```

## GitHub integration

### github.stack

Sync native Stack metadata for eligible linear PR chains

- **Type** `bool`
- **Git key** `stackit.github.stack`
- **Project path** `github.stack`
- **Default** `false`

```bash
stackit config set github.stack true
```

## Merge settings

### merge.method

Merge method: squash, merge, rebase

- **Type** `string`
- **Git key** `stackit.merge.method`
- **Project path** `merge.method`
- **Default** (not set)
- **Options** `squash`, `merge`, `rebase`

```bash
stackit config set merge.method squash
```

## CI validation

### ci.command

Command to run

- **Type** `string`
- **Git key** `stackit.ci.command`
- **Project path** `ci.command`
- **Default** (not set)

```bash
stackit config set ci.command "make test"
```

### ci.timeout

Timeout in seconds

- **Type** `int`
- **Git key** `stackit.ci.timeout`
- **Project path** `ci.timeout`
- **Default** `600`
- **Minimum** `1`

```bash
stackit config set ci.timeout 600
```

## Other settings

### undo.depth

Max snapshots

- **Type** `int`
- **Git key** `stackit.undo.depth`
- **Project path** `undo.depth`
- **Default** `10`
- **Minimum** `1`

```bash
stackit config set undo.depth 10
```

### undo.enabled

Take snapshots before mutations (set false to skip undo overhead)

- **Type** `bool`
- **Git key** `stackit.undo.enabled`
- **Project path** `undo.enabled`
- **Default** `true`

```bash
stackit config set undo.enabled false
```

### maxConcurrency

0 = auto-detect

- **Type** `int`
- **Git key** `stackit.maxConcurrency`
- **Project path** `maxConcurrency`
- **Default** `0`
- **Minimum** `0`

```bash
stackit config set maxConcurrency 0
```

## Worktree settings

### worktree.basePath

Base directory (empty = auto)

- **Type** `string`
- **Git key** `stackit.worktree.basePath`
- **Project path** `worktree.basePath`
- **Default** (not set)

```bash
stackit config set worktree.basePath ../worktrees
```

### worktree.autoClean

Clean during sync

- **Type** `bool`
- **Git key** `stackit.worktree.autoClean`
- **Project path** `worktree.autoClean`
- **Default** `true`

```bash
stackit config set worktree.autoClean false
```

## Split command

### split.hunkSelector

tui or git

- **Type** `string`
- **Git key** `stackit.split.hunkSelector`
- **Project path** `split.hunkSelector`
- **Default** `tui`
- **Options** `tui`, `git`

```bash
stackit config set split.hunkSelector tui
```

## PR navigation

### navigation.when

always, never, multiple

- **Type** `string`
- **Git key** `stackit.navigation.when`
- **Project path** `navigation.when`
- **Default** `multiple`
- **Options** `always`, `never`, `multiple`

```bash
stackit config set navigation.when multiple
```

### navigation.location

body, comment, none

- **Type** `string`
- **Git key** `stackit.navigation.location`
- **Project path** `navigation.location`
- **Default** `body`
- **Options** `body`, `comment`, `none`

```bash
stackit config set navigation.location body
```

### navigation.marker

Current branch marker

- **Type** `string`
- **Git key** `stackit.navigation.marker`
- **Project path** `navigation.marker`
- **Default** `👈`

```bash
stackit config set navigation.marker 👈
```

### navigation.showMerged

Show merged history

- **Type** `bool`
- **Git key** `stackit.navigation.showMerged`
- **Project path** `navigation.showMerged`
- **Default** `true`

```bash
stackit config set navigation.showMerged false
```


## Team configuration (`.stackit.yaml`)

For team-wide settings that should be shared across all contributors, create a `.stackit.yaml` file in your repository root and commit it to version control. Team settings act as defaults that individual developers can override in their personal git config.

See the [Team Collaboration Guide](../workflows/collaboration.md) for collaboration patterns using shared configuration.

```yaml
# .stackit.yaml - Team-wide defaults

trunk: main
trunks:
  - develop
  - staging

# Branch naming pattern
branch:
  pattern: "{username}/{date}/{message}"

# Stack topology
stack:
  shape: tree

# PR submission settings
submit:
  footer: true
  draft: false
  web: never
  labels:
    - needs-review
  reviewers:
    - teammate1
  assignees: []

# GitHub integration
github:
  stack: false

# Merge method: squash, merge, rebase
merge:
  method: squash

# CI validation
ci:
  command: "make test"
  timeout: 600

# Undo history
undo:
  depth: 10
  enabled: true

# Worktree settings
worktree:
  basePath: ""
  autoClean: true

# Split command
split:
  hunkSelector: tui

# Concurrency
maxConcurrency: 0

# PR navigation display
navigation:
  when: multiple
  location: body
  marker: 👈
  showMerged: true

# Post-worktree-create hooks (require approval on first run)
hooks:
  post-worktree-create:
    - npm install
    - mise install

```
