// Package delete provides functionality for deleting branches and their metadata.
package delete

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/validation"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
	worktreeutil "github.com/getstackit/stackit/internal/worktree"
	"github.com/getstackit/stackit/internal/worktree/session"
	"github.com/getstackit/stackit/internal/xslices"
)

// Options contains options for deleting branches
type Options struct {
	BranchName string
	Downstack  bool
	Force      bool
	Upstack    bool
}

// Engine lists exactly the engine methods delete calls: the branch
// validators, deletion and reparenting, remote metadata cleanup, and the
// worktree registry for stacks that disappear entirely.
type Engine interface {
	validation.BranchValidationEngine
	actions.OwnershipEngine
	Trunk() engine.Branch
	AllBranches() engine.Branches
	Graph(ctx context.Context, strategy engine.SortStrategy) *engine.StackGraph
	FindNearestNonExcludedAncestor(startParent string, isExcluded func(name string) bool) string
	GetDeletionStatuses(ctx context.Context, branchNames []string) (engine.DeletionStatuses, error)
	DeleteBranches(ctx context.Context, branches engine.Branches) ([]string, error)
	ApplyParentUpdatesAfterRemovals(ctx context.Context, updates []engine.BranchParentUpdate, removed []string) error
	DeleteRemoteMetadataForBranches(ctx context.Context, branchNames []string) error
	GetWorktreeForStack(ctx context.Context, stackRoot string) (*engine.WorktreeInfo, error)
	RemoveWorktree(ctx context.Context, path engine.WorktreePath) error
	UnregisterWorktree(ctx context.Context, stackRoot string) error
}

// Deps are the collaborators delete needs. Adapters build them from their own
// runtime state; the action never sees bootstrap types.
type Deps struct {
	Engine Engine
	actions.MutationDeps
}

// Action deletes a branch and its metadata.
func Action(ctx context.Context, deps Deps, opts Options, handler Handler) (Result, error) {
	eng, out := deps.Engine, deps.Out

	// Use null handler if none provided
	if handler == nil {
		handler = &NullHandler{}
	}
	defer handler.Cleanup()

	branchName := opts.BranchName
	if branchName == "" {
		currentBranch := eng.CurrentBranch(ctx)
		if currentBranch == nil {
			return Result{}, errors.New("no branch specified and not on a branch")
		}
		branchName = currentBranch.Name()
	}

	if branchName == "" {
		return Result{}, errors.New("no branch specified and not on a branch")
	}

	// Validate branch can be deleted
	if err := (validation.Chain{
		validation.BranchMustNotBeTrunk(eng, branchName),
		validation.BranchMustBeTracked(eng, branchName),
	}).Validate(); err != nil {
		return Result{}, err
	}

	branch := eng.GetBranch(branchName)

	// Custom worktree anchor check with helpful guidance
	if branch.IsWorktreeAnchor() {
		return Result{}, fmt.Errorf("cannot delete branch %s because it is a worktree anchor; use 'stackit worktree remove' to remove the worktree first", branchName)
	}

	// Build StackGraph for efficient traversals
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)

	// Determine branches to delete
	toDelete := engine.BranchesOf(branch)

	if opts.Upstack {
		upstack := graph.Upstack(branch, engine.ExcludeCurrentBranch)
		toDelete = toDelete.Concat(upstack)
	}

	if opts.Downstack {
		downstack := graph.Downstack(branch, engine.ExcludeCurrentBranch)
		toDelete = downstack.Concat(toDelete)
	}

	for _, candidate := range toDelete {
		if err := graph.Snapshot().CheckWorktreeBaseRemoval(candidate.Name()); err != nil {
			return Result{}, err
		}
	}

	// Deletion rewrites metadata and can reparent surviving children, so it has
	// the same worktree-ownership boundary as other stack mutations. A caller
	// operating from the owning managed worktree still passes this check, which
	// preserves delete's deliberate full-stack worktree cleanup below.
	managedCleanupAnchors, err := managedCleanupAnchors(ctx, eng, deps.Here, toDelete)
	if err != nil {
		return Result{}, err
	}

	handler.Start(len(toDelete))

	// Precompute deletion statuses once (used for confirmation and divergence-preserving reparenting).
	toDeleteNames := toDelete.Names()
	statuses, err := eng.GetDeletionStatuses(ctx, toDeleteNames)
	if err != nil {
		return Result{}, fmt.Errorf("failed to check deletion statuses: %w", err)
	}

	// Confirm if not forced and not merged/closed
	if !opts.Force {
		for _, b := range toDelete {
			status := statuses.For(b.Name())
			if !status.SafeToDelete {
				// If handler is interactive, prompt for confirmation
				if handler.IsInteractive() {
					confirmed, err := handler.PromptConfirm(b.Name(), status.Reason)
					if err != nil {
						return Result{}, err
					}
					if !confirmed {
						handler.OnBranch(b.Name(), StatusSkipped, nil)
						handler.Complete(0, 1)
						return Result{}, nil
					}
				} else if status.Reason == "" {
					return Result{}, fmt.Errorf("branch %s is not merged/closed; use --force to delete anyway", b.Name())
				}
			}
		}
	}

	// Snapshot once the deletion is settled — after the confirmation prompt, so
	// declining leaves the undo stack untouched, and before the first mutation.
	// Deleting reparents surviving children and restacks them, which can
	// conflict, and abort needs a rollback point that belongs to this delete.
	deps.Snapshots.Take(ctx, actions.NewSnapshot("delete",
		actions.WithArgs(toDeleteNames...),
		actions.WithFlag(opts.Upstack, "--upstack"),
		actions.WithFlag(opts.Downstack, "--downstack"),
		actions.WithFlag(opts.Force, "--force"),
	))

	// Preserve divergence for survivors whose parent is being deleted as merged/empty.
	// This mirrors clean-branches behavior and avoids replaying already-merged parent commits.
	preReparentedChildren, err := preReparentChildrenWithPreservedDivergence(ctx, eng, out, toDelete, statuses)
	if err != nil {
		return Result{}, err
	}

	// Track children that will need restacking (only for the last branch in the stack if deleting multiple)
	// Actually, if we delete a middle branch, its children are reparented to its parent.
	// If we delete a whole stack, only children of the stack need restacking onto the stack's parent.

	// Delete branches and get children to restack
	childrenToRestack, err := eng.DeleteBranches(ctx, toDelete)
	if err != nil {
		return Result{}, err
	}
	childrenToRestack = xslices.Unique(slices.Concat(childrenToRestack, preReparentedChildren))

	// Batch delete remote metadata for deleted branches
	branchNames := toDeleteNames
	if err := eng.DeleteRemoteMetadataForBranches(ctx, branchNames); err != nil {
		out.Debug("Failed to batch delete remote metadata: %v", err)
	}

	for _, name := range branchNames {
		handler.OnBranch(name, StatusDeleted, nil)
		out.Info("Deleted branch %s", output.BranchName(name))
	}

	// Identify stack roots that were deleted (branches whose parent is trunk)
	// and clean up any associated worktrees
	deletedStackRoots := []string{}
	trunkName := eng.Trunk().Name()
	for _, b := range toDelete {
		parent := b.Parent()
		if parent == nil || parent.Name() == trunkName {
			deletedStackRoots = append(deletedStackRoots, b.Name())
		}
	}

	// Cleanup worktrees and get path if user was in a deleted worktree
	var mainRepoDirForSwitch string
	deletedStackRoots = xslices.Unique(slices.Concat(deletedStackRoots, managedCleanupAnchors))
	if len(deletedStackRoots) > 0 {
		mainRepoDirForSwitch = cleanupWorktreesForDeletedStacks(ctx, eng, out, deps.Here, deletedStackRoots)
	}

	// Restack children if any
	if len(childrenToRestack) > 0 {
		handler.OnRestack(len(childrenToRestack))
		out.Info("Restacking children of deleted %s...", actions.Pluralize("branch", len(toDelete)))
		branches := engine.BranchesFromNames(eng, childrenToRestack)
		if err := deps.Restack.Restack(ctx, branches); err != nil {
			return Result{}, fmt.Errorf("failed to restack children: %w", err)
		}
	}

	handler.Complete(len(toDelete), 0)
	return Result{MainRepoDirForSwitch: mainRepoDirForSwitch}, nil
}

// managedCleanupAnchors enforces normal worktree ownership unless a caller in
// the main repository is deleting every non-anchor branch owned by a managed
// worktree. That full-stack deletion is delete's intentional cleanup workflow:
// it removes the worktree registration after removing its stack.
func managedCleanupAnchors(ctx context.Context, eng Engine, here actions.Here, toDelete engine.Branches) ([]string, error) {
	// Resolve worktree ownership from a single registration listing
	// instead of one OwningWorktree call (two git reads each) per branch
	// examined below, including every branch in the repo while checking anchor
	// completeness.
	owners, err := actions.LoadWorktreeOwners(ctx, eng)
	if err != nil {
		return nil, fmt.Errorf("cannot list managed worktrees: %w", err)
	}
	// A malformed registration counts as no owner here: it exempts nothing
	// from the guard below, where EnsureCanModify refuses it, and it must
	// not block cleanup of an unrelated worktree's stack.
	owningWorktree := func(branch engine.Branch) *engine.WorktreeInfo {
		owner, ownerErr := owners.Owner(branch)
		if ownerErr != nil {
			return nil
		}
		return owner
	}

	selected := make(map[string]bool, len(toDelete))
	for _, branch := range toDelete {
		selected[branch.Name()] = true
	}

	anchors := make(map[string]bool)
	for _, branch := range toDelete {
		if owner := owningWorktree(branch); owner != nil {
			anchors[owner.AnchorBranch] = true
		}
	}

	cleanup := make([]string, 0, len(anchors))
	for anchor := range anchors {
		complete := !here.InManagedWorktree
		for _, candidate := range eng.AllBranches() {
			if candidate.IsWorktreeAnchor() {
				continue
			}
			if owner := owningWorktree(candidate); owner != nil && owner.AnchorBranch == anchor && !selected[candidate.Name()] {
				complete = false
				break
			}
		}
		if complete {
			cleanup = append(cleanup, anchor)
		}
	}

	guarded := make([]engine.Branch, 0, len(toDelete))
	for _, branch := range toDelete {
		owner := owningWorktree(branch)
		if owner == nil || !anchors[owner.AnchorBranch] || !slices.Contains(cleanup, owner.AnchorBranch) {
			guarded = append(guarded, branch)
		}
	}
	if err := actions.EnsureCanModify(ctx, eng, here, guarded...); err != nil {
		return nil, err
	}
	return cleanup, nil
}

func preReparentChildrenWithPreservedDivergence(ctx context.Context, eng Engine, out output.Output, toDelete engine.Branches, statuses engine.DeletionStatuses) ([]string, error) {
	toDeleteSet := make(map[string]bool, len(toDelete))
	for _, b := range toDelete {
		toDeleteSet[b.Name()] = true
	}

	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	reparentedChildren := make([]string, 0)
	reparentedSet := make(map[string]bool)
	var moves []engine.BranchParentMove

	for _, deleted := range toDelete {
		deletedName := deleted.Name()
		status := statuses.For(deletedName)
		if !shouldPreserveDivergenceOnDelete(status.Kind) {
			continue
		}

		targetParentName := deleted.ParentOrTrunk()
		targetParentName = eng.FindNearestNonExcludedAncestor(targetParentName, func(name string) bool {
			return toDeleteSet[name]
		})

		for _, child := range graph.ChildBranches(deleted) {
			childName := child.Name()
			if toDeleteSet[childName] {
				continue
			}

			moves = append(moves, engine.BranchParentMove{Branch: childName, NewParent: targetParentName})
			out.Debug("Will pre-reparent %s to %s while preserving divergence", childName, targetParentName)
			if !reparentedSet[childName] {
				reparentedSet[childName] = true
				reparentedChildren = append(reparentedChildren, childName)
			}
		}
	}

	// Apply every pre-reparent in one batch; divergence points are captured
	// before any mutation.
	if len(moves) > 0 {
		updates := make([]engine.BranchParentUpdate, len(moves))
		for i, move := range moves {
			updates[i] = engine.BranchParentUpdate{
				Branch:    move.Branch,
				NewParent: move.NewParent,
				Mode:      engine.DivergencePreserve,
			}
		}
		if err := eng.ApplyParentUpdatesAfterRemovals(ctx, updates, toDelete.Names()); err != nil {
			return nil, fmt.Errorf("failed to pre-reparent children: %w", err)
		}
	}

	return reparentedChildren, nil
}

func shouldPreserveDivergenceOnDelete(kind engine.DeletionReasonKind) bool {
	switch kind {
	case engine.DeletionReasonMergedPR, engine.DeletionReasonMergedIntoTrunk, engine.DeletionReasonEmptyWithPR:
		return true
	default:
		return false
	}
}

// cleanupWorktreesForDeletedStacks removes worktrees for stack roots that have been deleted.
// Best-effort - errors are logged but don't fail the delete operation.
func cleanupWorktreesForDeletedStacks(ctx context.Context, eng Engine, out output.Output, here actions.Here, deletedStackRoots []string) string {
	var mainRepoDir string

	for _, stackRoot := range deletedStackRoots {
		wt, err := eng.GetWorktreeForStack(ctx, stackRoot)
		if err != nil || wt == nil {
			continue // No worktree registered for this stack
		}

		if reason := session.Read(wt.Path).CleanupBlocker(); reason != "" {
			out.Warn("Keeping worktree %s: %s", wt.Path, reason)
			continue
		}
		// Check if user is in this worktree - we'll need to navigate back to main repo
		if here.InManagedWorktree && here.Worktree != nil &&
			here.Worktree.AnchorBranch == stackRoot {
			mainRepoDir = wt.MainRepoDir
		}

		out.Info("Removing worktree for deleted stack %s", output.BranchName(stackRoot))

		// Remove worktree directory if it exists
		if _, statErr := os.Stat(wt.Path.String()); statErr == nil {
			if removeErr := worktreeutil.RemoveInactive(ctx, eng, wt.Path); removeErr != nil {
				out.Warn("Keeping worktree %s: %v", wt.Path, removeErr)
				continue
			}
		}

		// Unregister the worktree from the registry
		if unregErr := eng.UnregisterWorktree(ctx, stackRoot); unregErr != nil {
			out.Debug("Failed to unregister worktree for %s: %v", stackRoot, unregErr)
		}
	}

	return mainRepoDir
}
