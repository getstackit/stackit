package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/getstackit/stackit/internal/git"
)

// ApplySplitToCommits creates branches at specified commit points
func (e *engineImpl) ApplySplitToCommits(ctx context.Context, opts ApplySplitOptions) error {
	if len(opts.BranchNames) != len(opts.BranchPoints) {
		return fmt.Errorf("invalid number of branch names: got %d names but %d branch points", len(opts.BranchNames), len(opts.BranchPoints))
	}

	if !slices.Contains(opts.BranchNames, opts.BranchToSplit) {
		if err := e.StackSnapshot(ctx, SortStrategyAlphabetical).CheckWorktreeBaseRemoval(opts.BranchToSplit); err != nil {
			return err
		}
	}

	// Sibling splits write metadata directly rather than going through
	// TrackBranch, so validate their final topology before any refs move.
	// This must happen before taking e.mu: the shared linear validator builds
	// a graph and therefore takes its own read locks.
	if opts.AsSibling && e.linearStacks {
		meta, err := e.readMetadata(opts.BranchToSplit)
		if err != nil {
			return fmt.Errorf("failed to read metadata: %w", err)
		}
		if parent := meta.GetParentBranchName(); parent != nil {
			if err := e.validateLinearSiblingSplit(ctx, *parent, opts.BranchToSplit, opts.BranchNames); err != nil {
				return err
			}
		}
	}

	lastBranchName, children, err := e.createSplitBranches(ctx, opts)
	if err != nil {
		return err
	}

	// Everything below calls methods that take e.mu themselves, so it must run
	// after createSplitBranches has released it.

	var removed []string
	if !slices.Contains(opts.BranchNames, opts.BranchToSplit) {
		removed = []string{opts.BranchToSplit}
	}

	// Update children to point to last branch.
	// Note: This applies in both chain and sibling modes. In sibling mode, the split
	// branches are siblings (share the same parent), but children of the original branch
	// still need to be reparented to the branch that continues the stack (the last/newest
	// branch, which is typically the original branch name if it was preserved).
	if lastBranchName != opts.BranchToSplit {
		// Validate the final shape: until it is deleted below, a dropped original
		// is still a sibling of the first new branch.
		moves := MovesTo(children, lastBranchName)
		if err := e.validateLinearParentMovesAfterRemovals(ctx, moves, removed); err != nil {
			return err
		}
		if err := e.reparentPreservingDivergence(ctx, moves); err != nil {
			return fmt.Errorf("failed to reparent children to %s: %w", lastBranchName, err)
		}
	}

	// Delete original branch if not in branchNames
	if len(removed) > 0 {
		if err := e.DeleteBranch(ctx, e.GetBranch(opts.BranchToSplit)); err != nil {
			return fmt.Errorf("failed to delete original branch: %w", err)
		}
	}

	if err := e.CheckoutBranch(ctx, e.GetBranch(lastBranchName)); err != nil {
		return fmt.Errorf("failed to checkout branch %s: %w", lastBranchName, err)
	}

	return nil
}

// createSplitBranches creates and tracks the new branches under e.mu. It
// returns the last (newest) one and the children the original branch had.
func (e *engineImpl) createSplitBranches(ctx context.Context, opts ApplySplitOptions) (string, []string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Get metadata for the branch being split
	meta, err := e.readMetadata(opts.BranchToSplit)
	if err != nil {
		return "", nil, fmt.Errorf("failed to read metadata: %w", err)
	}

	if meta.GetParentBranchName() == nil {
		return "", nil, fmt.Errorf("branch %s has no parent", opts.BranchToSplit)
	}

	// Capture the original stack ID to preserve it on new branches
	var originalStackID string
	if meta.GetStackID() != nil {
		originalStackID = *meta.GetStackID()
	}

	parentBranchName := *meta.GetParentBranchName()
	parentRevision := *meta.GetParentBranchRevision()
	children := slices.Clone(e.state.childrenMap[opts.BranchToSplit])

	// Reverse branch points (newest to oldest -> oldest to newest)
	reversedBranchPoints := make([]int, len(opts.BranchPoints))
	for i, point := range opts.BranchPoints {
		reversedBranchPoints[len(opts.BranchPoints)-1-i] = point
	}

	// Keep track of the last branch's name + SHA for metadata
	// In sibling mode, all branches share the same parent, so we don't update these
	lastBranchName := parentBranchName
	lastBranchRevision := parentRevision

	// Create each branch
	for idx, branchName := range opts.BranchNames {
		// Get commit SHA at the offset
		branchRevision, err := e.git.ReadRevisions(ctx, fmt.Sprintf("%s~%d", opts.BranchToSplit, reversedBranchPoints[idx])).One()
		if err != nil {
			return "", nil, fmt.Errorf("failed to get commit SHA at offset %d: %w", reversedBranchPoints[idx], err)
		}

		// Create branch at that SHA
		err = e.git.CreateBranchForce(ctx, branchName, branchRevision)
		if err != nil {
			return "", nil, fmt.Errorf("failed to create branch %s: %w", branchName, err)
		}

		// Preserve PR info if branch name matches original
		var prInfo *PrInfo
		if branchName == opts.BranchToSplit {
			branchToSplit := e.GetBranch(opts.BranchToSplit)
			prInfo, _ = e.GetPrInfo(branchToSplit)
		}

		// Determine parent for this branch
		// In sibling mode: all branches share the original parent
		// In chain mode: each branch's parent is the previous branch
		branchParentName := lastBranchName
		branchParentRevision := lastBranchRevision
		if opts.AsSibling {
			branchParentName = parentBranchName
			branchParentRevision = parentRevision
		}

		// Track branch with parent
		newMeta := git.NewMetaFrom(git.MetaFields{
			ParentBranchName:     &branchParentName,
			ParentBranchRevision: &branchParentRevision,
		})

		// Preserve stack ID from original branch
		if originalStackID != "" {
			newMeta = newMeta.WithStackID(&originalStackID)
		}

		// Preserve PR info if applicable
		if prInfo != nil {
			newMeta = newMeta.WithPrInfo(&git.PrInfoPersistence{
				Number:  prInfo.Number,
				Title:   stringPtr(prInfo.Title),
				Body:    stringPtr(prInfo.Body),
				IsDraft: new(prInfo.IsDraft),
				State:   stringPtr(prInfo.State),
				Base:    stringPtr(prInfo.Base),
				URL:     stringPtr(prInfo.URL),
			})
		}

		if err := e.writeMetadata(ctx, branchName, newMeta); err != nil {
			return "", nil, fmt.Errorf("failed to write metadata for %s: %w", branchName, err)
		}

		// Update in-memory cache
		e.state.updateBranchStateFromMeta(branchName, newMeta)

		// Update last branch info (only matters for chain mode)
		lastBranchName = branchName
		lastBranchRevision = branchRevision
	}

	return lastBranchName, children, nil
}

// Detach detaches HEAD to a specific revision
func (e *engineImpl) Detach(ctx context.Context, revision string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Checkout the revision in detached HEAD state
	err := e.git.CheckoutDetached(ctx, revision)
	if err != nil {
		return fmt.Errorf("failed to detach HEAD: %w", err)
	}

	e.currentBranch = ""
	return nil
}

// DetachAndResetBranchChanges detaches HEAD and soft resets to the parent's merge base,
// leaving the branch's changes as unstaged modifications. This is used by split --by-hunk
// to allow the user to interactively re-stage changes into new branches.
func (e *engineImpl) DetachAndResetBranchChanges(ctx context.Context, branchName string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Get branch revision
	branch := e.GetBranch(branchName)
	branchRevision, err := branch.Revision(ctx)
	if err != nil {
		return fmt.Errorf("failed to get branch revision: %w", err)
	}

	// Get the parent branch
	parentBranchName := e.trunk
	if state := e.readState(branchName); state != nil {
		parentBranchName = state.Parent
	}

	// Get the merge base between this branch and its parent
	mergeBase, err := e.git.GetMergeBase(ctx, branchName, parentBranchName)
	if err != nil {
		return fmt.Errorf("failed to get merge base: %w", err)
	}

	// Detach HEAD to the branch revision first
	err = e.git.CheckoutDetached(ctx, branchRevision)
	if err != nil {
		return fmt.Errorf("failed to detach HEAD: %w", err)
	}

	// Soft reset to the merge base - this keeps all the branch's changes
	// but unstages them, allowing the user to re-stage them interactively
	err = e.git.MixedReset(ctx, mergeBase)
	if err != nil {
		err = fmt.Errorf("failed to mixed reset: %w", err)
		// Callers only get a guard once this succeeds, so reattach HEAD here,
		// even if the caller canceled.
		if restoreErr := e.git.CheckoutBranch(context.WithoutCancel(ctx), branchName); restoreErr != nil {
			return fmt.Errorf("%w (also failed to return to %s: %w)", err, branchName, restoreErr)
		}
		return err
	}

	e.currentBranch = ""
	return nil
}

// ForceCheckoutBranch checks out a branch
func (e *engineImpl) ForceCheckoutBranch(ctx context.Context, branch Branch) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	branchName := branch.Name()
	err := e.git.CheckoutBranchForce(ctx, branchName)
	if err != nil {
		return fmt.Errorf("failed to force checkout branch: %w", err)
	}

	e.currentBranch = branchName
	return nil
}
