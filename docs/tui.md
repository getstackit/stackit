# TUI Development Guide

## Quick Reference

**Creating a new TUI:**
1. Embed `core.BaseModel` in your model
2. Call `m.SignalReady()` in `Init()`
3. Call `m.HandleCommonMsg(msg)` in `Update()`
4. Use `style.Default*Styles()` for styling
5. Use `tree.NewRenderer()` for branch trees

**Handler pattern:**
- Interface in `internal/actions/<action>/handler.go`
- Implementation in `internal/cli/stack/<action>_handlers.go`
- Two implementations: `SimpleHandler` (text) + `InteractiveHandler` (TUI)

**Key constants:** `core.KeyCtrlC`, `core.KeyEnter`, `core.KeyEsc`, `core.KeyQuit`

---

## Interactive commands

### Tree and checkout

In `st tree -i` and `st co`, use the arrow keys or `j` and `k` to move.
Press `/` to search by branch, scope, or cached PR number. Enter jumps to
the match in the tree and checks it out in the checkout picker. Esc clears
the search. Display names can be shortened, so keep the full ref for actions.

| Key | Action |
| --- | --- |
| Space | Collapse or expand descendants |
| `.`, `t`, `]` | Jump to the current branch, trunk, or next stack root |
| `f`, `s`, `-` | Show the full ref, toggle stack scope, or revisit the previous checkout |
| `c`, `o` | Check out a branch or open its PR from the tree |
| `?` | Toggle shortcut help |

### Staging

When the index is empty and there are local changes, interactive `st create`
and plain `st modify` offer to stage everything, tracked files only, individual
files (Space toggles selection), or tracked hunks with Git. Only `create`
offers an empty branch. Esc or Ctrl+C cancels the prompt.

### Sync progress

`internal/cli/stack/sync_compact.go` renders changes and holds as rows and
keeps transient GitHub activity out of the completed output. The summary
counts holds and suggests recovery steps. Use `--verbose` for full branch
names and revisions. Piped output always uses full names.

Sync, restack, and submit set `BaseModel.OnCancel`. Pressing `q` or Ctrl+C
requests cancellation once. Keep rendering until the action completes so
the user sees partial results.

## Key Files

- `internal/tui/core/base_model.go` - BaseModel, ReadySignaler, key constants
- `internal/tui/style/colors.go` - Color constants, theme detection
- `internal/tui/style/theme.go` - Style structures (HeaderStyles, LayoutStyles, etc.)
- `internal/tui/components/tree/tree.go` - Stack tree renderer
- `internal/tui/runner.go` - Runner, SafeCmdFunc, Send utilities

## Elm Architecture Foundation

Bubble Tea implements The Elm Architecture (TEA), a functional pattern with three core components:

- **Model**: Single source of truth for all application state
- **Update**: Processes messages, returns `(Model, Cmd)` - state changes happen only here
- **View**: Pure render function returning a string - no side effects

This creates predictable, testable state management. All user interactions flow through typed messages, and the view is always a function of the current model state.

## Performance Rules

**Critical**: Bubble Tea can only process messages as fast as your `Update()` and `View()` methods execute. Violating these rules causes UI lag and message queue buildup.

### Never Do Expensive Work in Update/View

```go
// BAD - blocks the event loop
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
    result := fetchFromAPI()  // Blocks UI!
    m.data = result
    return m, nil
}

// GOOD - offload to tea.Cmd
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
    return m, m.fetchData()
}

func (m Model) fetchData() tea.Cmd {
    return func() tea.Msg {
        result := fetchFromAPI()  // Runs in goroutine
        return dataFetchedMsg{result}
    }
}
```

### Never Use Goroutines Directly

Always wrap async operations in `tea.Cmd`. Direct goroutines bypass the event loop and cause race conditions.

```go
// BAD - race condition
go func() {
    m.data = fetchData()  // Modifies state outside event loop!
}()

// GOOD - use tea.Cmd
return m, func() tea.Msg {
    return dataMsg{fetchData()}
}
```

## Message Ordering

**Gotcha**: Commands execute concurrently, so their resulting messages arrive in unpredictable order. User input remains ordered (single routine).

```go
// These may complete in any order
return m, tea.Batch(
    fetchUserCmd,
    fetchSettingsCmd,
)

// Use tea.Sequence when order matters
return m, tea.Sequence(
    validateCmd,
    submitCmd,  // Only runs after validate completes
)
```

This applies to `tea.Printf` too: returning one print command per incoming
message lets rows land in any order, and a `tea.Quit` returned alongside them
can exit before in-flight prints are processed. A model that streams rows to
scrollback should queue lines itself, keep one print in flight (chain it with a
"printed" message via `tea.Sequence` and flush the next coalesced batch when
that message arrives), and quit only after the queue drains. See
`internal/tui/components/sync/model.go`.

## Architecture

### Handler Pattern

Actions use a Handler interface to separate business logic from UI:

```
internal/actions/<action>/handler.go    - Defines Handler interface
internal/cli/stack/<action>_handlers.go - Implements handlers
```

Handler interfaces define:
- Callbacks for UI events (Start, OnStep, Complete, Cleanup)
- Prompts (PromptConfirm, PromptRename, etc.)
- `IsInteractive() bool` to check mode
- `NullHandler` struct for non-interactive/testing use

Handler interfaces are adapter boundaries. The action may define the interface, but the implementation belongs in the CLI/TUI layer.

### Boundary Rules

The handler pattern only works if the business logic stays on its side of the boundary:

- Business logic may call handler methods for prompts, progress, and completion events.
- Business logic should return structured results and errors.
- Business logic should not render terminal output directly with `output`, `style`, or Bubble Tea components.
- Business logic should not load config or construct concrete integration clients.
- CLI and TUI code should resolve config, construct dependencies, and decide how to present events/results.

If you are adding a new operation, put the orchestration in `internal/actions/<name>/` and keep the same boundary: actions own orchestration, CLI/TUI own presentation and interaction details.

### Handler Implementations

Provide two implementations:
- `SimpleHandler` - text output for non-TTY (embed `cli/common.BaseHandler`)
- `InteractiveHandler` - TUI for TTY

```go
func NewFooUI(out output.Output, logger output.Logger) (*tui.Runner, Handler) {
    if tui.IsTTY() {
        model := NewModel()
        runner := tui.NewRunner(model, out, logger)
        runner.Start()
        return runner, NewInteractiveHandler(out, runner, model)
    }
    return nil, NewSimpleHandler(out)
}

// Caller must cleanup
runner, handler := NewFooUI(ctx.Output, ctx.Logger)
if runner != nil {
    defer runner.Cleanup()
}
```

## Models

### BaseModel

Embed `core.BaseModel` for standard lifecycle handling. Import from `tui/core` to avoid import cycles.

```go
type Model struct {
    core.BaseModel  // Spinner, Done, Width, Height
    // ... fields
}

func (m *Model) Init() tea.Cmd {
    m.SignalReady()  // MUST call to prevent Send() race conditions
    return m.InitSpinner()
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
    if handled, cmd := m.HandleCommonMsg(msg); handled {
        return m, cmd
    }
    // Handle component-specific messages...
}
```

### Key Constants

Use constants from `tui/core` instead of string literals:

```go
core.KeyCtrlC  // "ctrl+c"
core.KeyEnter  // "enter"
core.KeyEsc    // "esc"
core.KeyQuit   // "q"
core.KeyUp     // "up"
core.KeyDown   // "down"
```

### Status Types

Use `core.Status` for state tracking:

```go
core.StatusPending  // not started
core.StatusActive   // in progress
core.StatusDone     // completed successfully
core.StatusError    // failed
core.StatusSkipped  // bypassed
core.StatusWaiting  // waiting on dependency
```

### Message Types

Define typed messages for communication. Never use raw strings.

```go
type PhaseStartMsg struct{ Phase Phase }
type CompleteMsg struct{ Summary string }
```

## Styling

Import from `tui/style`. Never use inline `lipgloss.NewStyle()` with magic color numbers.

```go
headerStyles := style.DefaultHeaderStyles()
headerStyles.Title.Render("Select Branch")

layoutStyles := style.DefaultLayoutStyles()
layoutStyles.Container.Render(content)  // standard margin (1, 2)

selectionStyles := style.DefaultSelectionStyles()
selectionStyles.Highlighted.Render("> " + item)

statusStyles := style.DefaultStatusStyles()
statusStyles.Done.Render("Complete")
```

### Color Constants

```go
style.ColorPrimary   // 205 - magenta, titles/emphasis
style.ColorSuccess   // 42  - green, done states
style.ColorError     // 196 - red, error states
style.ColorWarning   // 214 - orange, warnings
style.ColorInsert    // 10  - bright green, new items
style.ColorPending   // 240 - dark gray, pending
```

## Tree Rendering

Always use `tree.StackTreeRenderer` for branch visualizations. Never implement custom tree rendering.

```go
renderer := tree.NewRenderer(data)
renderer.SetAnnotation(branchName, tree.BranchAnnotation{
    CustomLabel: "(marker)",
})
lines := renderer.RenderStack(trunk, tree.RenderOptions{
    HideSummary: true,           // hide PR info for previews
    SkipSelectionPrefix: true,   // omit cursor padding
})
```

For virtual trees (e.g., showing where a branch will be inserted), implement `tree.Data` interface. See `virtualDirectionTree` in `direction_select.go`.

Branch annotation *data* (PR/CI/review status, commit stats, worktree
ownership) is built in `internal/actions/stackview` (`BuildWorktreeIndex`,
`MinimalAnnotation`, `FullAnnotation`, `BaseAnnotation`); tui only renders it.
Convert with `tui.TreeAnnotation(...)` before `SetAnnotations`.

## Terminal Management

### Pause/Resume for Prompts

```go
func (h *InteractiveHandler) PromptConfirm(preview Preview) (bool, error) {
    if h.runner != nil {
        h.runner.Pause()
        defer h.runner.Resume()
    }
    return tui.PromptConfirm("Proceed?", true)
}
```

**Handing off to a plain-terminal workflow.** When a prompt answer hands control
to a workflow that writes to the plain terminal (e.g. "Resolve conflicts now?" →
the conflict workflow's file list and continue/abort guidance), release the TUI
permanently instead of resuming it: send `CompleteMsg{}`, `Wait()`, then
`Cleanup()`. The sync model drains its ordered print queue before quitting, so
rows already sent still land above the workflow's output. After the release,
`Send`/`Complete` on the runner are no-ops, so any outcome reported later must
go to plain output — `InteractiveSyncHandler` records the release and prints its
final summary through `output.Output` instead (see `promptResolveConflicts` and
`finish` in `internal/cli/stack/sync_handlers.go`). Actions skip that summary
when the workflow returns `ErrConflictWorkflow`, so the workflow's instructions
stay the last thing on screen. On decline, cancel, or error, `Resume()` as
usual.

### Error Handling

```go
// Panic recovery for IO operations
cmd := tui.SafeCmdFunc("fetch-data", logger, func() tea.Msg {
    return doFetch()
})

// Timeout protection for critical messages
runner.MustSend(msg)  // 5s timeout, logs on failure
```

## Patterns

### Multi-Step Flows

Use a single model with explicit state machine, not multiple bubbletea programs:

```go
type flowState int
const (
    stateSelecting flowState = iota
    stateConfirming
)

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
    switch m.state {
    case stateSelecting:
        return m.updateSelecting(msg)
    case stateConfirming:
        return m.updateConfirming(msg)
    }
    return m, nil
}
```

### Async Operations

Use `tea.Cmd` for async work, return results as typed messages:

```go
func (m Model) validate() tea.Cmd {
    return func() tea.Msg {
        return validationResultMsg{doValidation()}
    }
}
```

### Preview -> Confirm -> Execute

1. Build preview data
2. Call `handler.PromptConfirm*(preview)`
3. If confirmed, execute
4. Call `handler.Complete(result)`

For operations that might fail, run validation early and include results in the preview.

### Live Validation

Pass `ValidateSelection` callback to `LogOptions`. The LogModel handles debouncing and displays results in the footer.

### Hierarchical Model Design

For complex applications, organize models as a tree where the root model routes messages to children:

```go
type RootModel struct {
    core.BaseModel
    activeView  viewType
    listModel   *ListModel
    detailModel *DetailModel
}

func (m *RootModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
    // 1. Handle global keys directly
    if key, ok := msg.(tea.KeyMsg); ok {
        switch key.String() {
        case core.KeyCtrlC:
            return m, tea.Quit
        }
    }

    // 2. Broadcast resize to all children
    if _, ok := msg.(tea.WindowSizeMsg); ok {
        m.listModel.Update(msg)
        m.detailModel.Update(msg)
    }

    // 3. Route other messages to active child
    switch m.activeView {
    case viewList:
        return m.updateList(msg)
    case viewDetail:
        return m.updateDetail(msg)
    }
    return m, nil
}
```

### Receiver Type Considerations

While Bubble Tea examples use value receivers (functional style), pointer receivers enable:
- Persistent state changes in `Init()` and helper methods
- Shared state between model and handler

**Warning**: Avoid modifying model state outside the Update function - this creates race conditions.

## Layout Best Practices

### Dynamic Dimensions

Use lipgloss's `Height()` and `Width()` methods instead of hardcoded offsets:

```go
// BAD - breaks when adding borders/padding
contentHeight := m.Height - 5

// GOOD - calculate from rendered components
headerHeight := lipgloss.Height(headerView)
footerHeight := lipgloss.Height(footerView)
contentHeight := m.Height - headerHeight - footerHeight
```

### Layer-Based Rendering

Render components in consistent layers:

```go
func (m Model) View() string {
    header := m.renderHeader()
    content := m.renderContent()
    footer := m.renderFooter()

    return lipgloss.JoinVertical(
        lipgloss.Left,
        header,
        content,
        footer,
    )
}
```

## Branch Names in Command Output

Interactive rows shorten `<user>/<timestamp>/<slug>` branch names to the slug
with `style.DisplayBranchName`. Route names through a `style.BranchNameResolver`
seeded with every branch the run may render: when two branches share a slug,
both print in full. `--verbose` on `sync` and `restack` shows full names and
revision hashes. Keep full names where the user needs the real ref (diverged
and deleted rows, `st restack --branch` advice), and in all piped (non-TTY)
output so scripts can pass names back to `stackit checkout`.

## Debugging

### Replay Command Output

The TUI lab replays deterministic events through the production command handlers,
without changing Git branches or making remote requests. Run it in a terminal:

```bash
mise exec -- go run ./apps/st-tui restack success
mise exec -- go run ./apps/st-tui restack held
mise exec -- go run ./apps/st-tui sync diverged
mise exec -- go run ./apps/st-tui submit success
```

Run without arguments to list scenarios. Use `--delay 100ms` before the command
to speed up playback. Review both the live display and the output retained after
exit: warnings, exceptional skips, and recovery commands must survive completion.

### Message Inspection

Dump messages to a file during development for visibility into message flow:

```go
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
    if os.Getenv("DEBUG_TUI") != "" {
        f, _ := os.OpenFile("/tmp/tui-debug.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
        fmt.Fprintf(f, "%T: %+v\n", msg, msg)
        f.Close()
    }
    // ... rest of update
}
```

Then tail in another terminal: `tail -f /tmp/tui-debug.log`

### Testing with teatest

Use Charm's teatest for end-to-end testing:

```go
func TestModel(t *testing.T) {
    m := NewModel()
    tm := teatest.NewTestModel(t, m)

    tm.Send(tea.KeyMsg{Type: tea.KeyEnter})
    tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("test")})

    out := tm.FinalModel(t).(Model)
    assert.Equal(t, "expected", out.value)
}
```

## Terminal Recovery

Panics in commands don't properly reset terminal state, leaving the terminal in raw mode. If this happens, run `reset` in the terminal to restore normal operation.

Use `tui.SafeCmdFunc` for panic recovery in commands:

```go
cmd := tui.SafeCmdFunc("operation-name", logger, func() tea.Msg {
    return riskyOperation()  // Panic is caught and logged
})
```
