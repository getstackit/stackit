package move

import (
	"context"
	"errors"

	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/engine"
)

// Preview contains information about the planned move for confirmation
type Preview struct {
	SourceBranch     string   // Branch being moved
	OldParent        string   // Current parent branch
	NewParent        string   // Target parent branch
	Commits          []string // Commit subjects that will be moved
	Descendants      []string // Descendant branches that will be restacked
	HasConflicts     bool     // Whether the move will cause conflicts
	ConflictBranch   string   // Which branch would have conflicts (if any)
	ConflictError    string   // Error message describing the conflict
	ConflictingFiles []string // Files that have conflicts (if any)
}

// Handler receives events from move action
type Handler interface {
	// OnRename is called when a branch is renamed due to scope change
	OnRename(oldName, newName string)

	// Cleanup restores terminal state (may be no-op)
	Cleanup()

	// IsInteractive returns true if the handler supports interactive prompts
	IsInteractive() bool

	// PromptRename prompts user to confirm branch rename due to scope change
	PromptRename(oldName, oldScope, newScope string) (bool, error)

	// PromptConfirmMove displays a preview of the move and asks for confirmation.
	// Returns true to proceed with the move, false to cancel.
	// If the preview reports conflicts, returning true means the user has opted
	// to proceed and resolve conflicts manually via `stackit continue`.
	// In non-interactive mode, returns true (auto-confirm).
	PromptConfirmMove(preview Preview) (bool, error)

	// PromptSelectOnto prompts user to select a new parent when --onto is not provided.
	// Returns the selected branch and any precomputed rebase specs.
	PromptSelectOnto(ctx context.Context, sourceBranch string) (string, []engine.RebaseSpec, error)
}

// NullHandler is a no-op handler for when nil is passed.
// It embeds handler.NullBase for Cleanup() and IsInteractive().
type NullHandler struct {
	handler.NullBase
}

// OnRename implements Handler.
func (h *NullHandler) OnRename(string, string) {}

// PromptRename implements Handler.
func (h *NullHandler) PromptRename(string, string, string) (bool, error) { return false, nil }

// PromptConfirmMove implements Handler. Returns true (auto-confirm) for null handler.
func (h *NullHandler) PromptConfirmMove(Preview) (bool, error) { return true, nil }

// PromptSelectOnto implements Handler. Returns error for null handler.
func (h *NullHandler) PromptSelectOnto(context.Context, string) (string, []engine.RebaseSpec, error) {
	return "", nil, errors.New("target branch must be specified for move")
}
