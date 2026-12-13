package branch

import (
	"fmt"

	"github.com/getstackit/stackit/internal/term"

	"github.com/getstackit/stackit/internal/actions/create"
	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui"
	"github.com/getstackit/stackit/internal/tui/style"
)

// NewCreateUI creates a runner and handler pair for create operations.
// The runner manages terminal state; the handler processes events.
// Caller must defer runner.Cleanup() to restore terminal on exit.
// Currently returns nil runner as there's no TUI component yet.
func NewCreateUI(ctx *app.Context, onto string) (*tui.Runner, create.Handler) {
	if term.IsInteractive() {
		return nil, &InteractiveCreateHandler{SimpleCreateHandler: NewSimpleCreateHandler(ctx.Output), ctx: ctx, onto: onto}
	}
	return nil, NewSimpleCreateHandler(ctx.Output)
}

// SimpleCreateHandler provides streaming text output for create operations
type SimpleCreateHandler struct {
	common.BaseHandler
	parentBranch string
}

// NewSimpleCreateHandler creates a new SimpleCreateHandler
func NewSimpleCreateHandler(out output.Output) *SimpleCreateHandler {
	return &SimpleCreateHandler{
		BaseHandler: common.NewBaseHandler(out),
	}
}

// Start is called at the beginning of create
func (h *SimpleCreateHandler) Start(parentBranch string) {
	h.Lock()
	defer h.Unlock()
	h.parentBranch = parentBranch
}

// OnStep is called for each step in the create process
func (h *SimpleCreateHandler) OnStep(step create.Step, status handler.StepStatus, message string) {
	h.Lock()
	defer h.Unlock()

	// Only show meaningful messages for completed/failed steps
	switch status {
	case handler.StatusCompleted:
		h.printStepCompleted(step, message)
	case handler.StatusFailed:
		h.Output.Error("Failed: %s", message)
	case handler.StatusSkipped:
		// Skip silently for most steps
		if step == create.StepCommit {
			h.Output.Info("No staged changes; created a branch with no commit.")
		}
	}
}

// Complete is called when create finishes
func (h *SimpleCreateHandler) Complete(result create.Result) {
	h.Lock()
	defer h.Unlock()

	h.Output.Info("Created branch %s on %s",
		style.ColorCurrentBranch(result.BranchName),
		style.ColorBranchName(result.ParentBranch))
}

// PromptStageChanges skips staging for simple handler (non-interactive)
func (h *SimpleCreateHandler) PromptStageChanges(_, _ int) (git.StagingOptions, error) {
	return git.StagingOptions{}, nil
}

// PromptScope returns empty string for simple handler (non-interactive)
func (h *SimpleCreateHandler) PromptScope(_ string) (string, error) {
	return "", nil
}

// PromptChildToMove returns "all" for the simple handler (non-interactive).
func (h *SimpleCreateHandler) PromptChildToMove(_ []string) (string, error) {
	return "all", nil
}

func (h *SimpleCreateHandler) printStepCompleted(_ create.Step, _ string) {
	// Most steps are silent - output is handled in Complete
	// Only show certain steps for verbose feedback
	// Worktree creation is shown by the action itself
}

// InteractiveCreateHandler provides interactive prompts for create operations
type InteractiveCreateHandler struct {
	*SimpleCreateHandler
	ctx  *app.Context
	onto string
}

// IsInteractive returns true for interactive handler
func (h *InteractiveCreateHandler) IsInteractive() bool { return true }

// Complete keeps the new branch and its base together even for generated names.
func (h *InteractiveCreateHandler) Complete(result create.Result) {
	h.Output.Info("%s Created %s → %s", style.MarkSuccess(),
		style.ColorBranchName(style.DisplayBranchName(result.ParentBranch)),
		style.ColorBranchName(style.DisplayBranchName(result.BranchName)))
}

// PromptStageChanges prompts user to stage unstaged changes
func (h *InteractiveCreateHandler) PromptStageChanges(tracked, untracked int) (git.StagingOptions, error) {
	parent := h.onto
	if parent == "" {
		parent = h.parentBranch
	}
	return promptStaging(h.ctx, "Create on "+parent, tracked, untracked, true)
}

// PromptScope prompts user for a scope value when pattern contains {scope}
func (h *InteractiveCreateHandler) PromptScope(patternHint string) (string, error) {
	prompt := fmt.Sprintf("Branch pattern uses {scope}: %s\nEnter scope (or Enter to skip):", patternHint)
	return tui.PromptTextInput(prompt, "")
}

// PromptChildToMove asks which child branch to move onto the newly inserted
// branch, offering an "All children" option plus each child individually.
func (h *InteractiveCreateHandler) PromptChildToMove(children []string) (string, error) {
	options := make([]tui.SelectOption, 0, 1+len(children))
	options = append(options, tui.SelectOption{Label: "All children", Value: "all"})
	for _, child := range children {
		options = append(options, tui.SelectOption{Label: child, Value: child})
	}
	return tui.PromptSelect("Which child should be moved onto the new branch?", options, 0)
}
