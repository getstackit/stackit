// Package undo provides functionality for undoing stackit operations using snapshots.
package undo

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/timeutil"
)

// Options contains options for the undo command
type Options struct {
	SnapshotID string // Optional: specific snapshot to restore (skips interactive selection)
	Force      bool   // Optional: skip confirmation prompt
}

// Engine lists exactly the engine methods undo calls.
type Engine interface {
	actions.RecoveryEngine
	actions.TopologyEngine
	Snapshots() ([]engine.SnapshotInfo, error)
}

// Deps are the collaborators undo needs.
type Deps struct {
	Engine   Engine
	Out      output.Output
	RepoRoot string
	// LinearStacks reflects stack.shape=linear, for the restored-topology warning.
	LinearStacks bool
}

// Action performs the undo operation
func Action(ctx context.Context, deps Deps, opts Options, h Handler) error {
	configCtx := ctx
	ctx = git.WithoutSubmoduleRecursion(ctx)
	eng := deps.Engine

	// Use null handler if none provided
	if h == nil {
		h = &NullHandler{}
	}
	defer h.Cleanup()

	h.Start()

	// Get all available snapshots
	snapshots, err := eng.Snapshots()
	if err != nil {
		return fmt.Errorf("failed to get snapshots: %w", err)
	}

	if len(snapshots) == 0 {
		h.Complete(true, "No undo history available.")
		return nil
	}

	h.OnSnapshotList(snapshots)

	var selectedSnapshotID string

	// If snapshot ID is provided, use it directly
	if opts.SnapshotID != "" {
		// Verify the snapshot exists
		if !slices.ContainsFunc(snapshots, func(snap engine.SnapshotInfo) bool { return snap.ID == opts.SnapshotID }) {
			return fmt.Errorf("snapshot %s not found", opts.SnapshotID)
		}
		selectedSnapshotID = opts.SnapshotID
	} else {
		// Interactive selection
		switch {
		case len(snapshots) == 1:
			// Only one snapshot, use it directly
			selectedSnapshotID = snapshots[0].ID
			h.OnStep(fmt.Sprintf("Restoring to: %s", snapshots[0].DisplayName), handler.StatusStarted)
		case h.IsInteractive():
			// Multiple snapshots - use handler for interactive selection
			selected, err := h.SelectSnapshot(snapshots)
			if err != nil {
				return fmt.Errorf("failed to select snapshot: %w", err)
			}
			selectedSnapshotID = selected
		default:
			// Non-interactive mode with multiple snapshots - use most recent
			selectedSnapshotID = snapshots[0].ID
			h.OnStep(fmt.Sprintf("Using most recent snapshot: %s", snapshots[0].DisplayName), handler.StatusStarted)
		}
	}

	// Find the selected snapshot info for display
	var selectedSnapshot *engine.SnapshotInfo
	for _, snap := range snapshots {
		if snap.ID == selectedSnapshotID {
			selectedSnapshot = &snap
			break
		}
	}

	if selectedSnapshot == nil {
		return errors.New("selected snapshot not found")
	}

	// Count how many snapshots will be "undone" (all snapshots newer than the selected one)
	undoneCount := 0
	for _, snap := range snapshots {
		if snap.Timestamp.After(selectedSnapshot.Timestamp) {
			undoneCount++
		}
	}

	// Show confirmation prompt
	confirmMessage := fmt.Sprintf(
		"This will restore the repository to the state before '%s' (%s).",
		selectedSnapshot.Command,
		timeutil.FormatTimeAgo(selectedSnapshot.Timestamp),
	)
	if undoneCount > 0 {
		confirmMessage += fmt.Sprintf(" This will undo %d subsequent action(s).", undoneCount)
	}
	confirmMessage += " Are you sure?"

	confirmed := opts.Force
	if !opts.Force && h.IsInteractive() {
		confirmed, err = h.PromptConfirm(confirmMessage, false)
		if err != nil {
			return fmt.Errorf("failed to get confirmation: %w", err)
		}
	}

	if !confirmed {
		h.Complete(true, "Undo canceled.")
		return nil
	}

	alignSubmodules := actions.PrepareSubmoduleRecovery(configCtx, deps.RepoRoot, "undo", deps.Out)

	// Abort any in-progress Git operations that might interfere with restoration
	if eng.IsRebaseInProgress(ctx) {
		h.OnStep("Aborting in-progress rebase before undo...", handler.StatusStarted)
		if err := eng.RebaseAbort(ctx); err != nil {
			return fmt.Errorf("failed to abort rebase: %w", err)
		}
		h.OnStep("Aborted in-progress rebase", handler.StatusCompleted)
	}
	if eng.IsMergeInProgress(ctx) {
		h.OnStep("Aborting in-progress merge before undo...", handler.StatusStarted)
		if err := eng.MergeAbort(ctx); err != nil {
			return fmt.Errorf("failed to abort merge: %w", err)
		}
		h.OnStep("Aborted in-progress merge", handler.StatusCompleted)
	}

	if err := actions.CheckRestoreWorktree(ctx, eng, deps.RepoRoot, "undo"); err != nil {
		return err
	}

	// Perform the restoration
	h.OnStep("Restoring repository state...", handler.StatusStarted)
	if err := eng.RestoreSnapshot(ctx, selectedSnapshotID); err != nil {
		return fmt.Errorf("failed to restore snapshot: %w", err)
	}
	// A successful restore supersedes this checkout's interrupted command.
	// Until then, a failed undo must leave abort's rollback point intact.
	if err := config.ClearContinuationState(deps.RepoRoot); err != nil {
		deps.Out.Warn("Snapshot restored but could not clear the old conflict state: %v", err)
	}
	// "Before the command" includes the working tree the command consumed, so
	// restoring only refs would drop the user's uncommitted changes on the
	// floor. Best effort: the rollback itself has already succeeded, and the
	// capture is named so the work stays reachable either way.
	if restored, worktreeErr := eng.RestoreWorktree(ctx, selectedSnapshotID); worktreeErr != nil {
		deps.Out.Warn("Could not restore the uncommitted changes from before '%s': %v", selectedSnapshot.Command, worktreeErr)
	} else if restored {
		deps.Out.Info("Restored the uncommitted changes you had before '%s'.", selectedSnapshot.Command)
	}
	alignSubmodules(ctx)
	actions.WarnIfNonLinearRestore(ctx, eng, deps.Out, deps.LinearStacks, "Undo")

	h.Complete(true, fmt.Sprintf("Successfully restored to state before '%s'.", selectedSnapshot.Command))

	return nil
}
