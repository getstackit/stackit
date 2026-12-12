## Trunk branches

### trunk

Primary trunk branch

**Default**: `main`

**Example**:

```bash
stackit config set trunk main
```

### trunks

Additional trunk branches (e.g., release branches)

**Default**: (not set)

**Example**:

```bash
stackit config set trunks "develop, release"
```

## Branch naming

### branch.pattern

Branch naming pattern

**Placeholders: {username}, {date}, {message}, {scope}**

**Default**: (not set)

**Example**:

```bash
stackit config set branch.pattern "{username}/{date}/{message}"
```

## Stack topology

### stack.shape

tree or linear (linear prevents forks below non-trunk branches)

**Default**: `tree`

**Options**: `tree`, `linear`

**Example**:

```bash
stackit config set stack.shape tree
```

## PR submission

### submit.footer

Include navigation footer

**Default**: `true`

**Example**:

```bash
stackit config set submit.footer false
```

### submit.draft

Create as draft

**Default**: `false`

**Example**:

```bash
stackit config set submit.draft true
```

### submit.web

Open in browser: always, created, never

**Default**: `never`

**Options**: `always`, `created`, `never`

**Example**:

```bash
stackit config set submit.web never
```

### submit.labels

Default labels

### submit.reviewers

Default reviewers

### submit.assignees

Default assignees

## GitHub integration

### github.stack

Sync native Stack metadata for eligible linear PR chains

**Default**: `false`

**Example**:

```bash
stackit config set github.stack true
```

## Merge settings

### merge.method

Merge method: squash, merge, rebase

**Default**: (not set)

**Options**: `squash`, `merge`, `rebase`

**Example**:

```bash
stackit config set merge.method squash
```

## CI validation

### ci.command

Command to run

**Default**: (not set)

**Example**:

```bash
stackit config set ci.command "make test"
```

### ci.timeout

Timeout in seconds

**Default**: `600`

**Example**:

```bash
stackit config set ci.timeout 600
```

## Other settings

### undo.depth

Max snapshots

**Default**: `10`

**Example**:

```bash
stackit config set undo.depth 10
```

### undo.enabled

Take snapshots before mutations (set false to skip undo overhead)

**Default**: `true`

**Example**:

```bash
stackit config set undo.enabled false
```

### maxConcurrency

0 = auto-detect

**Default**: `0`

**Example**:

```bash
stackit config set maxConcurrency 0
```

## Worktree settings

### worktree.basePath

Base directory (empty = auto)

### worktree.autoClean

Clean during sync

**Default**: `true`

**Example**:

```bash
stackit config set worktree.autoClean false
```

## Split command

### split.hunkSelector

tui or git

**Default**: `tui`

**Options**: `tui`, `git`

**Example**:

```bash
stackit config set split.hunkSelector tui
```

## PR navigation

### navigation.when

always, never, multiple

**Default**: `multiple`

**Options**: `always`, `never`, `multiple`

**Example**:

```bash
stackit config set navigation.when multiple
```

### navigation.location

body, comment, none

**Default**: `body`

**Options**: `body`, `comment`, `none`

**Example**:

```bash
stackit config set navigation.location body
```

### navigation.marker

Current branch marker

**Default**: `👈`

**Example**:

```bash
stackit config set navigation.marker 👈
```

### navigation.showMerged

Show merged history

**Default**: `true`

**Example**:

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
