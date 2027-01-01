package worktree

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
	worktreeutil "github.com/getstackit/stackit/internal/worktree"
)

// DetachOptions contains options for the detach action.
type DetachOptions struct {
	Selector WorktreeSelector // Worktree name or anchor branch
	Policy   RemovalPolicy    // Whether detach may discard uncommitted changes
}

// DetachAction removes a worktree while preserving all branches.
func DetachAction(ctx context.Context, deps Deps, opts DetachOptions) error {
	entry, err := getWorktreeEntry(ctx, deps, opts.Selector)
	if err != nil {
		return err
	}
	if refusal := entry.detachRefusal(opts.Policy); refusal != "" {
		return errors.New(refusal)
	}

	if entry.Lifecycle.NeedsRepair() {
		if entry.Lifecycle.Exists() {
			if _, err := worktreeutil.RemovePath(ctx, deps.Engine, entry.Path, opts.Policy); err != nil {
				return fmt.Errorf("failed to remove worktree at %s: %w", entry.Path, err)
			}
		} else if err := removeMissingRegistration(ctx, deps, entry.Path); err != nil {
			return fmt.Errorf("failed to remove missing worktree registration: %w", err)
		}
		if err := deps.Engine.UnregisterWorktree(ctx, entry.AnchorBranch); err != nil {
			return fmt.Errorf("failed to unregister invalid worktree: %w", err)
		}
		deps.Out.Success("Detached invalid worktree %s", output.BranchName(entry.displayName()))
		return nil
	}

	snapshot, err := snapshotWorktree(ctx, deps, entry)
	if err != nil {
		return err
	}

	// A --from dependency is separate from the anchor's ownership parent.
	// Validate the resulting stack before removing even a forced checkout.
	parent := snapshot.AnchorParent
	if dep := entry.Dependency; dep != nil && len(snapshot.ChildNames) > 0 {
		if dep.Status == "missing" {
			return errors.New(engine.MissingWorktreeBaseReason(dep.Branch, entry.AnchorBranch))
		}
		parent = dep.Branch
	}
	updates := make([]engine.BranchParentUpdate, 0, len(snapshot.ChildNames))
	originalParents := make([]engine.BranchParentUpdate, 0, len(snapshot.ChildNames))
	for _, child := range snapshot.ChildNames {
		updates = append(updates, engine.BranchParentUpdate{
			Branch: child, NewParent: parent, FromWorktreeAnchor: entry.AnchorBranch,
		})
		originalParents = append(originalParents, engine.BranchParentUpdate{Branch: child, NewParent: entry.AnchorBranch})
	}
	snapshot.restoreParents, err = deps.Engine.PrepareParentUpdatesAfterRemovals(ctx, originalParents, nil)
	if err != nil {
		return fmt.Errorf("cannot prepare child rollback: %w", err)
	}
	reparent, err := deps.Engine.PrepareParentUpdatesAfterRemovals(ctx, updates, []string{entry.AnchorBranch})
	if err != nil {
		return fmt.Errorf("cannot reparent children to %s: %w", parent, err)
	}

	mutation := worktreeMutation{snapshot: snapshot}
	mutation.pathRemoved, err = removeWorktreeOrPruneMissing(ctx, deps, snapshot.Info.Path, opts.Policy)
	if err != nil {
		if opts.Policy.DiscardsChanges() {
			return fmt.Errorf("failed to force remove worktree at %s: %w", snapshot.Info.Path, err)
		}
		return fmt.Errorf("failed to remove worktree at %s: %w (use --force to discard uncommitted changes)", snapshot.Info.Path, err)
	}
	mutation.reparented = len(updates) > 0
	if err := reparent(ctx); err != nil {
		return mutation.rollback(ctx, deps, fmt.Errorf("failed to reparent children to %s: %w", parent, err), RestoreChildren)
	}
	if snapshot.anchorDeletion != nil {
		if err := snapshot.anchorDeletion.Delete(ctx); err != nil {
			return mutation.rollback(ctx, deps, fmt.Errorf("failed to delete anchor branch %s: %w", snapshot.Info.AnchorBranch, err), RestoreChildren)
		}
		mutation.anchorDeleted = true
		deps.Out.Debug("Deleted anchor branch %s", snapshot.Info.AnchorBranch)
	}
	if err := deps.Engine.UnregisterWorktree(ctx, snapshot.Info.AnchorBranch); err != nil {
		return mutation.rollback(ctx, deps, fmt.Errorf("failed to unregister worktree: %w", err), RestoreChildren)
	}
	mutation.unregistered = true
	deps.Out.Success("Detached worktree %s", output.BranchName(snapshot.Info.Name.String()))
	return nil
}
