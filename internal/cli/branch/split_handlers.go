package branch

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/branchname"
	"github.com/getstackit/stackit/internal/term"

	tea "charm.land/bubbletea/v2"

	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/actions/split"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/editor"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui"
	splitcomp "github.com/getstackit/stackit/internal/tui/components/split"
	"github.com/getstackit/stackit/internal/tui/style"
)

// NewSplitUI selects the handler for the current terminal.
func NewSplitUI(out output.Output) split.Handler {
	h := &SimpleSplitHandler{BaseHandler: common.NewBaseHandler(out)}
	if term.IsInteractive() {
		return &TUISplitHandler{SimpleSplitHandler: h}
	}
	return h
}

// SimpleSplitHandler provides streaming text output for split operations
type SimpleSplitHandler struct {
	common.BaseHandler
}

// Start implements split.Handler.
func (*SimpleSplitHandler) Start(string, split.Style) {}

// OnStep is called for each step in the split process
func (h *SimpleSplitHandler) OnStep(_ split.Step, _ handler.StepStatus, _ string) {
	// Steps are handled silently in simple handler
}

// OnBranchCreated is called when a new branch is created during split
func (h *SimpleSplitHandler) OnBranchCreated(branchName string) {
	h.Lock()
	defer h.Unlock()
	h.Output.Info("Created branch %s", style.ColorBranchName(branchName))
}

// Complete is called when split finishes
func (h *SimpleSplitHandler) Complete(result split.ActionResult) {
	h.Lock()
	defer h.Unlock()

	if len(result.NewBranches) > 0 {
		h.Output.Info("Split %s into %d branches",
			style.ColorBranchName(result.OriginalBranch),
			len(result.NewBranches))
	}
}

// PromptCommitMessageWithContext returns a generated default message in non-interactive mode
func (h *SimpleSplitHandler) PromptCommitMessageWithContext(ctx split.CommitMessageContext) (string, error) {
	return splitcomp.GenerateDefaultCommitMessage(ctx.Files, ctx.OriginalCommitMessage), nil
}

// TUISplitHandler provides interactive TUI prompts for split operations.
type TUISplitHandler struct {
	*SimpleSplitHandler
}

// IsInteractive returns true as this handler supports interactive prompts
func (h *TUISplitHandler) IsInteractive() bool {
	return true
}

// PromptSplitType asks the user to choose between available split types.
func (h *TUISplitHandler) PromptSplitType(_ context.Context, availableTypes []split.TypeChoice) (split.Style, error) {
	if !term.IsInteractive() {
		return "", errors.ErrCanceled
	}

	// Convert types to component format
	compTypes := make([]splitcomp.TypeChoice, len(availableTypes))
	for i, t := range availableTypes {
		compTypes[i] = splitcomp.TypeChoice{
			Style:       splitcomp.Style(t.Style),
			Label:       t.Label,
			Description: t.Description,
			Available:   t.Available,
		}
	}

	model := splitcomp.NewModel(compTypes)

	// Run as standalone program (no alt screen to avoid flashing between views)
	p := tea.NewProgram(model, tea.WithInput(os.Stdin), tea.WithOutput(os.Stdout))
	finalModel, err := p.Run()
	if err != nil {
		return "", err
	}

	if m, ok := finalModel.(*splitcomp.Model); ok {
		result := m.Result()
		if result.Canceled {
			return "", errors.ErrCanceled
		}
		return split.Style(result.Style), nil
	}

	return "", errors.New("unexpected model type")
}

// PromptDirection asks the user where to place the new branch using an interactive tree view.
func (h *TUISplitHandler) PromptDirection(ctx context.Context, dirCtx split.DirectionContext) (split.Direction, error) {
	if !term.IsInteractive() {
		return "", errors.ErrCanceled
	}

	// Use the existing direction selector which has the tree preview
	selected, err := tui.PromptDirectionSelect(ctx, dirCtx.Engine, dirCtx.CurrentBranch, dirCtx.ParentBranch, dirCtx.Children)
	if err != nil {
		return "", err
	}

	return split.Direction(selected), nil
}

// ShowHunkSummary displays a summary of the remaining changes
func (h *TUISplitHandler) ShowHunkSummary(diff string) {
	h.Output.Info("Remaining changes:")
	for line := range strings.SplitSeq(diff, "\n") {
		h.Output.Info("  %s", line)
	}
	h.Output.Info("")
}

// PromptCommitMessage asks the user to enter or edit a commit message.
func (h *TUISplitHandler) PromptCommitMessage(defaultMsg string) (string, error) {
	if !term.IsInteractive() {
		return defaultMsg, nil
	}

	msg, err := editor.Open(defaultMsg, "COMMIT_EDITMSG-*")
	if err != nil {
		return "", err
	}
	return editor.CleanMessage(msg), nil
}

// PromptCommitMessageWithContext prompts for commit message with full context displayed.
// Uses an inline textarea editor that shows the split context (files, direction, etc.).
func (h *TUISplitHandler) PromptCommitMessageWithContext(ctx split.CommitMessageContext) (string, error) {
	if !term.IsInteractive() {
		// In non-interactive mode, generate a sensible default
		return splitcomp.GenerateDefaultCommitMessage(ctx.Files, ctx.OriginalCommitMessage), nil
	}

	// Generate a sensible default commit message based on original commit
	defaultMsg := splitcomp.GenerateDefaultCommitMessage(ctx.Files, ctx.OriginalCommitMessage)

	// Create the inline commit editor model
	editorCfg := splitcomp.CommitEditorConfig{
		DefaultMessage: defaultMsg,
		Files:          ctx.Files,
		Direction:      splitcomp.Direction(ctx.Direction),
		CurrentBranch:  ctx.CurrentBranch,
	}
	model := splitcomp.NewCommitEditorModel(editorCfg)

	// Run as standalone program
	p := tea.NewProgram(model, tea.WithInput(os.Stdin), tea.WithOutput(os.Stdout))
	finalModel, err := p.Run()
	if err != nil {
		return "", err
	}

	if m, ok := finalModel.(*splitcomp.CommitEditorModel); ok {
		if m.Canceled() {
			return "", errors.ErrCanceled
		}
		msg := m.Message()
		if msg == "" {
			return "", errors.New("commit message cannot be empty")
		}
		return msg, nil
	}

	return "", errors.New("unexpected model type")
}

// PromptBranchName asks the user to enter a branch name
func (h *TUISplitHandler) PromptBranchName(defaultName string, sessionNames []string, allBranchNames *engine.BranchSet, originalBranchName string) (string, error) {
	if !term.IsInteractive() {
		return defaultName, nil
	}

	branchName, err := tui.PromptTextInput(
		fmt.Sprintf("Enter branch name (default: %s):", defaultName),
		defaultName,
	)
	if err != nil {
		return "", err
	}

	if branchName == "" {
		branchName = defaultName
	}

	// Validate: empty names not allowed
	if strings.TrimSpace(branchName) == "" {
		return "", errors.New("branch name cannot be empty")
	}

	// Validate: check for invalid characters and Git branch name rules
	if err := branchname.Validate(branchName); err != nil {
		return "", err
	}

	// Validate: don't allow names already picked in this split session
	if slices.Contains(sessionNames, branchName) {
		return "", fmt.Errorf("branch name %q is already used by another branch in this split", branchName)
	}

	// Validate: don't allow existing branch names (except the original being split)
	if branchName != originalBranchName && allBranchNames.Contains(branchName) {
		return "", fmt.Errorf("branch name %q already exists in the repository", branchName)
	}

	return branchName, nil
}

// PromptContinueOrCancel asks user whether to continue after no changes were staged
func (h *TUISplitHandler) PromptContinueOrCancel() (bool, error) {
	if !term.IsInteractive() {
		return false, nil
	}

	options := []tui.SelectOption{
		{Label: "Try again", Value: "continue"},
		{Label: "Cancel split", Value: "cancel"},
	}

	selected, err := tui.PromptSelect("No changes staged. What would you like to do?", options, 0)
	if err != nil {
		return false, err
	}

	return selected == "continue", nil
}

// PromptEditCommitMessage asks whether the user wants to edit the commit message
func (h *TUISplitHandler) PromptEditCommitMessage() (bool, error) {
	if !term.IsInteractive() {
		return false, nil
	}

	return tui.PromptConfirm("Edit commit message?", true)
}

// PromptSelectHunks displays the hunk selector TUI and returns selected hunks.
// This uses a separate full-screen tea.Program for the hunk selection.
func (h *TUISplitHandler) PromptSelectHunks(hunks []git.Hunk) ([]git.Hunk, error) {
	if !term.IsInteractive() {
		return nil, errors.ErrCanceled
	}

	return tui.PromptSelectHunks(hunks)
}
