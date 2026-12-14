# Configuration System

## Quick Reference

**Key files:**
- `internal/config/config_git.go` - High-level typed interface (`GitConfig`)
- `internal/config/keys.go` - Key constants and defaults
- `internal/config/metadata.go` - Option registry for CLI operations, validation, reset and documentation
- `internal/config/project_config.go` - Team config (`.stackit.yaml`)
- `internal/git/config.go` - Low-level git config access (`ConfigStore`)

See [Adding New Configuration](#adding-new-configuration) for the registry pattern.

**Priority:** Personal git config > `.stackit.yaml` > defaults

---

## Overview

Stackit uses a layered configuration system with the following priority order:

1. **Personal Git Config** (highest priority) - Stored in `.git/config`, not shared
2. **Team Project Config** - Stored in `.stackit.yaml`, committed and shared with team
3. **Defaults** (lowest priority) - Built-in sensible defaults

This allows teams to define shared settings that individual developers can override locally.

## Repository Configuration (Git Config)

Repository-level settings are stored in `.git/config` using git's native configuration system with a `stackit.` prefix.

### Storage Mechanism

All keys are namespaced under `stackit.*`:

```bash
# Reading a value
git config --local stackit.trunk

# Writing a value
git config --local stackit.trunk main

# Multi-value keys (like additional trunks)
git config --local --add stackit.trunks develop
```

### Configuration Keys

The [configuration reference](https://getstackit.github.io/stackit/cli/config/)
lists the Git key, YAML path, type, default and allowed values for each option.
Generate it from the current checkout with `go run ./apps/cli docs config`.

### Code Location

The configuration system is implemented across several files:

```
internal/config/
├── config_git.go      # GitConfig - high-level typed interface
├── keys.go            # Configuration key constants and defaults
├── metadata.go        # Config option metadata registry
├── template.go        # Template generation for `stackit config init`
├── interface.go       # Configurer interface definition
├── branch_pattern.go  # Branch naming pattern parsing
└── migrate.go         # Legacy JSON migration

internal/git/
└── config.go          # ConfigStore - low-level git config access
```

### ConfigStore (Low-Level)

`internal/git/config.go` provides direct access to git config:

```go
type ConfigStore struct {
    repoRoot string
}

// Core operations
func (c *ConfigStore) Get(key string) (string, error)
func (c *ConfigStore) GetAll(key string) ([]string, error)  // Multi-value keys
func (c *ConfigStore) Set(key, value string) error
func (c *ConfigStore) Add(key, value string) error          // Add to multi-value
func (c *ConfigStore) Unset(key string) error               // Remove all values
func (c *ConfigStore) Exists(key string) bool               // Check if key exists

// Typed helpers
func (c *ConfigStore) GetBool(key string) (bool, error)
func (c *ConfigStore) GetBoolWithDefault(key string, def bool) bool
func (c *ConfigStore) GetInt(key string) (int, error)
func (c *ConfigStore) GetIntWithDefault(key string, def int) int
func (c *ConfigStore) SetBool(key string, value bool) error
func (c *ConfigStore) SetInt(key string, value int) error
```

### GitConfig (High-Level)

`internal/config/config_git.go` wraps ConfigStore with typed methods:

```go
type GitConfig struct {
    repoRoot string
    store    *git.ConfigStore
}

// Example methods
func (c *GitConfig) Trunk() string
func (c *GitConfig) SetTrunk(trunk string) error
func (c *GitConfig) AllTrunks() []string
func (c *GitConfig) IsTrunk(branch string) bool
func (c *GitConfig) BranchNamePattern() string
func (c *GitConfig) SubmitFooter() bool
func (c *GitConfig) UndoStackDepth() int
```

### Loading Configuration

Configuration is loaded through `internal/app/context.go`:

```go
// Standard loading (includes auto-migration)
cfg, err := config.LoadConfig(repoRoot)

// Via app context
ctx, err := app.NewContextAutoWithWriter(ctx, repoRoot, opts, writer)
// Access via ctx.Config
```

## Project Configuration (.stackit.yaml)

Team-shared configuration is stored in `.stackit.yaml` at the repository root. This file is committed to git and shared with all team members. These settings act as team defaults that can be overridden by personal git config.

### File Format

```yaml
# Team trunk branch (most commonly changed)
trunk: main

# Additional trunk branches (e.g., release branches)
trunks:
  - develop
  - staging

# Branch naming pattern for the team
branch:
  pattern: "{username}/{date}/{message}"

# Stack topology. Linear mode is compatible with GitHub native Stacked PRs.
stack:
  shape: tree  # tree or linear

# PR submission settings
submit:
  footer: true  # Include stackit footer in PR descriptions
  draft: false  # Create PRs as drafts by default
  web: never    # Open PRs in browser: always, created, or never
  labels:       # Default labels for PRs
    - needs-review
  reviewers:    # Default reviewers for PRs
    - teammate1
    - teammate2
  assignees:    # Default assignees for PRs
    - octocat

# GitHub integration settings
github:
  stack: true  # Sync native Stack metadata for eligible linear PR chains

# Merge method preference
merge:
  method: squash  # squash, merge, or rebase

# CI validation settings
ci:
  command: "make test"
  timeout: 600  # seconds

# Undo settings
undo:
  depth: 10  # Max snapshots to retain

# Worktree settings
worktree:
  basePath: ""  # Base directory for worktrees (empty = auto)
  autoClean: true  # Auto-remove clean, empty managed worktrees during sync

# Split settings
split:
  hunkSelector: tui  # tui or git

# Worktree hooks (require approval before execution)
hooks:
  post-worktree-create:
    - "npm install"
    - "make deps"
```

### Configuration Options

Run `stackit docs yaml-example` to print the complete example generated from
the registry. Personal and project lists are combined with duplicates removed.
Hook commands are project settings with separate [local approvals](#hook-approval-system).
For `ci.timeout` and `undo.depth`, zero in YAML means omitted. An explicit
`maxConcurrency: 0` selects automatic concurrency.

### Layered Configuration Example

```yaml
# .stackit.yaml (committed, shared with team)
trunk: develop
branch:
  pattern: "feature/{message}"
merge:
  method: squash
```

```bash
# Personal override in git config
git config --local stackit.trunk main
git config --local stackit.branch.pattern "{username}/{message}"
# merge.method still uses team setting: squash
```

### Code Location

```
internal/config/
└── project_config.go  # ProjectConfig struct and loading
```

### Loading Project Config

```go
type ProjectConfig struct {
    Trunk          string           `yaml:"trunk,omitempty"`
    Trunks         []string         `yaml:"trunks,omitempty"`
    Branch         BranchConfig     `yaml:"branch,omitempty"`
    Submit         SubmitConfig     `yaml:"submit,omitempty"`
    GitHub         GitHubConfig     `yaml:"github,omitempty"`
    Merge          MergeConfig      `yaml:"merge,omitempty"`
    CI             CIConfig         `yaml:"ci,omitempty"`
    Undo           UndoConfig       `yaml:"undo,omitempty"`
    Worktree       WorktreeConfig   `yaml:"worktree,omitempty"`
    Split          SplitConfig      `yaml:"split,omitempty"`
    Hooks          HooksConfig      `yaml:"hooks,omitempty"`
    MaxConcurrency *int             `yaml:"maxConcurrency,omitempty"`
    Navigation     NavigationConfig `yaml:"navigation,omitempty"`
}

// Load from repo root
cfg, err := config.LoadProjectConfig(repoRoot)
if cfg.HasTrunk() {
    // Use cfg.Trunk
}
```

## Hook Approval System

Hooks defined in `.stackit.yaml` require per-user approval before they
execute. Approvals are stored in local git config and never shared.

### Flow

1. Hook defined in `.stackit.yaml` (shared, committed).
2. User runs a command that would fire the hook.
3. Stackit prompts for approval if the command isn't yet approved.
4. Approval saved to `stackit.hooks.approved.<phase>` (local git config).
5. Subsequent runs skip the prompt.

Approvals stored under the legacy single key
`stackit.hooks.approvedPostWorktreeCreate` are read transparently for
backward compatibility.

See `docs/hooks.md` for the full reference: phase names, env-var payload,
`--no-verify` semantics, and example recipes (including the "block modify
on review" hook).

## Continuation State

Interrupted operations (e.g., merge conflicts during restack) store state for resumption:

**Location:** `.git/.stackit_continue`

**Format:** JSON

```go
type ContinuationState struct {
    BranchesToRestack     []string
    BranchesToSync        []string
    CurrentBranchOverride string
    RebasedBranchBase     string
}
```

**Code:** `internal/config/continuation.go`

## Migration from Legacy JSON

Older repositories may have configuration in `.git/.stackit_config` (JSON format). Stackit automatically migrates this to git config on first access.

### Migration Process

1. Check if `.git/.stackit_config` exists and `stackit.trunk` is not set
2. Read values from JSON file
3. Write to git config with `stackit.*` keys
4. Rename JSON file to `.stackit_config.migrated`

**Code:** `internal/config/migrate.go`

## Stack Shape (`stack.shape`)

Controls the topology Stackit will let you build.

| Value | Meaning |
|-------|---------|
| `tree` (default) | A branch may have any number of children. Stacks can fork. |
| `linear` | No non-trunk branch may have more than one child. Every stack is a simple chain. |

Trunk is always exempt: independent stacks rooted at trunk are what parallel
work looks like, so trunk keeps as many children as you like in both modes.

Set it per-developer or team-wide:

```bash
stackit config set stack.shape linear
```

```yaml
# .stackit.yaml
stack:
  shape: linear
```

### Why linear

GitHub's native Stacked PRs model a stack as a chain. Setting `stack.shape:
linear` keeps Stackit's topology within what that model can represent, so a
stack stays expressible on both sides.

### What it blocks

Enforcement sits on the engine's parent-assignment primitives (`SetParent`,
`ReparentBranch`, `ReparentBranchesToParents`, `ApplyParentUpdatesAfterRemovals`,
`ApplySplitToCommits`, and the restack plan), so every command routed through
them is covered rather than each having to remember the rule — `create`
including `--onto`, `move`, `track`, `split --as-sibling`, and restack-time
parent moves. The refusal names the parent and the children that would result:

```
linear stacks are enabled: api would have multiple children (api-tests, api-docs); set stack.shape to tree to allow forks
```

The fix is either to stack the new branch on the existing child instead of
beside it, or to switch back to `stack.shape tree`.

### Restored topologies stay valid

`stackit undo` and other snapshot restores replay a topology that was recorded
earlier, and that recorded shape may contain a fork created before linear mode
was enabled. Restoring it is allowed — the alternative is an undo that cannot
undo. Stackit warns instead:

```
undo restored a non-linear stack. stack.shape=linear will block new forks, but
this restored topology remains valid; set stack.shape to tree to make that explicit.
```

Existing forks are never rewritten by enabling linear mode. It constrains new
operations only.

**Source**: `internal/engine/branch_tracking.go` (`validateLinearParentMoves`,
`validateLinearSiblingSplit`), `internal/actions/linear_topology.go` (the
restore warning).

## Worktree Handling

For git worktrees, configuration is stored in the main repository's `.git` directory, ensuring all worktrees share the same configuration:

```go
// internal/config/repo_config.go
func resolveGitDir(repoRoot string) string {
    // Uses: git rev-parse --git-common-dir
    // Returns shared .git directory
}
```

## CLI Commands

```bash
# Interactive configuration editor
stackit config

# List all configuration
stackit config --list

# Show all configuration with sources (personal/team/default)
stackit config show

# Get a specific value
stackit config get branch.pattern
stackit config get submit.footer

# Set a value (personal override)
stackit config set branch.pattern "{username}/{date}/{message}"
stackit config set submit.footer false

# Unset a value (revert to team/default)
stackit config unset branch.pattern
stackit config unset merge.method

# Reset all personal configuration overrides
stackit config reset
```

`stackit config reset` clears the local `undo.enabled` override and hook
approvals for every phase, including phases no longer in `.stackit.yaml`.
Review and approve hooks again before they run. To keep approvals and reset
one setting, use `stackit config unset <key>`.

**Code:** `internal/cli/config.go`

## Adding New Configuration

Register the option in `internal/config/metadata.go`. For example, the
`undo.enabled` entry connects the CLI to the same methods used by Go callers.

```go
{
    YAMLPath: YAMLPathUndoEnabled,
    Binding: boolSetting((*GitConfig).UndoEnabled, (*GitConfig).SetUndoEnabled,
        func(p *ProjectConfig) *bool { return p.Undo.Enabled }),
    GitKey:      KeyUndoEnabled,
    Description: "Take snapshots before mutations (set false to skip undo overhead)",
    Default:     DefaultUndoEnabled,
    Section:     SectionUndo,
},
```

- Define the storage constants and default in `keys.go`. The CLI key comes
  from the Git key without `stackit.`. Every registered personal key is
  cleared by `config reset`. Leave the Git key empty for project-only commands.
- Use `stringSetting`, `boolSetting`, or `intSetting` with the typed
  `GitConfig` getter and validating setter. For an enum, share the setter's
  allowed values via `ValidValues`. For integers, set `Min`. Project validation
  reads both rules from the registry.
- Add the YAML field to `ProjectConfig` and return it from the binding.
  Use pointers when an explicit false or zero differs from omission.
  The getter resolves personal, team and default values in that order.
- For submit lists, use `submitListSetting` to register the merged getter,
  item name and add method. The CLI uses these for `.add` and `.clear`.
  Trunks use `listSetting` with separate CLI handling for removal and validation.
  Use `CLIExample` to show one argument when the YAML template differs.
- Run `go test ./internal/config -run TestGenerateConfigTemplate_Golden -update`
  and inspect the template diff. Then run `go test ./internal/config ./internal/cli`.
  Tests compare the registry with the Git constants and YAML fields and exercise
  personal overrides through the CLI.

### Using a Config Value in an Action

Actions (`internal/actions/*`) never load config from disk — a `forbidigo`
rule in `.golangci.yml` rejects `config.Load*` calls there. Config is loaded
once at bootstrap (`internal/app`, stored on `app.Context.Config` as a
`config.Configurer`) or by the adapter (`internal/cli`, `internal/api`), and
reaches the action in one of these forms, in order of preference:

1. **A resolved value on the request/options struct.** The adapter reads
   `ctx.Config.MyNewSetting()` and sets `Options.MyNewSetting`. Examples:
   `merge.WizardOptions.UndoStackDepth` / `LinearStacks`,
   `split.WizardOptions.BranchPattern`.
2. **A narrow interface defined next to the action**, when the action writes
   config back or needs a handful of related values. The adapter passes the
   loaded config, which satisfies it. Examples: `merge.MergeMethodConfig`
   (reads and persists `merge.method`), `init.Config` (writes the trunk),
   `worktree.RepoConfig` (the main repository's config, resolved by the CLI
   from the main repo directory when invoked inside a managed worktree).
3. **`ctx.Config` directly**, for settings read deep inside long-running flows
   that already take `*app.Context` (e.g. `worktree.autoClean` during sync,
   `ci.command` for multi-stack merge). Always nil-check it: demo mode and some
   tests build a context without config.

If an action needs a method `config.Configurer` does not expose, add it to the
interface (`internal/config/interface.go`) rather than type-asserting to
`*config.GitConfig`.

## Submit Command Config Flow

When adding config options that affect PR submission, values flow through multiple layers:

```
cli/stack/submit.go          → Loads config, builds submit.Options
  ↓
actions/submit/submit.go     → submit.Options struct (add ConfigXxx fields)
  ↓
actions/submit/planning.go   → Passes to MetadataOptions
  ↓
actions/submit/submit_metadata.go → MetadataOptions → PRMetadata
  ↓
github/pr_operations.go      → CreatePROptions/UpdatePROptions → GitHub API
```

**Key files for submit config:**
- `internal/cli/stack/submit.go` - Load config, populate `submit.Options`
- `internal/actions/submit/submit.go` - `Options` struct with `ConfigXxx` fields
- `internal/actions/submit/planning.go` - Pass config to `MetadataOptions`
- `internal/actions/submit/submit_metadata.go` - `MetadataOptions`, `PRMetadata` structs
- `internal/github/pr_operations.go` - `CreatePROptions` for GitHub API

**Pattern for submit config:**
```go
// 1. submit.go Options struct
type Options struct {
    // ... flags ...
    ConfigMyOption string // Config-driven option
}

// 2. cli/stack/submit.go - load and pass config
opts := submit.Options{
    // ... flags ...
    ConfigMyOption: cfg.MyOption(),
}

// 3. submit_metadata.go MetadataOptions
type MetadataOptions struct {
    // ...
    ConfigMyOption string
}

// 4. planning.go - pass to metadata
metadataOpts := MetadataOptions{
    ConfigMyOption: opts.ConfigMyOption,
}

// 5. Use in PreparePRMetadata or submitBranch
```

## Design Principles

1. **Layered configuration** - Personal git config > team project config > defaults
2. **Git-native storage** - Uses git config for personal settings, enabling standard git tooling
3. **Team consistency** - `.stackit.yaml` provides team-wide defaults
4. **Typed access** - High-level API provides type safety over raw string keys
5. **Sensible defaults** - All settings have defaults; missing keys don't error
6. **Automatic migration** - Legacy formats upgraded transparently
7. **Personal overrides** - Developers can override team settings without affecting others
