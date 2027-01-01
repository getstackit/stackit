package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/getstackit/stackit/internal/git"
)

// RestackOpts controls progress reporting for both restack paths.
type RestackOpts struct {
	Progress RestackBranchProgressFunc
}

// RestackBranches replays branches directly. Use ApplyRestack for prepared work.
func (e *engineImpl) RestackBranches(ctx context.Context, branches Branches, opts RestackOpts) (RestackBatchResult, error) {
	return e.restackBranches(ctx, branches, nil, opts.Progress)
}

// collectRestackData resolves the metadata and revisions restack planning and
// application need — the given branches, every tracked ancestor up to trunk,
// and trunk itself — in two batched reads instead of per-branch git calls.
// Consumers treat the maps as a point-in-time snapshot and fall back to
// individual reads on a miss.
func (e *engineImpl) collectRestackData(ctx context.Context, branchNames []string) (MetaMap, RevisionMap, MetadataSHAMap) {
	// Identify all potential parents and ancestors to fetch their metadata and revisions too
	e.mu.RLock()
	allInvolvedBranches := make(map[string]bool)
	for _, name := range branchNames {
		allInvolvedBranches[name] = true
		// Crawl up the branch state to find all ancestors
		current := name
		for {
			state := e.readState(current)
			if state != nil && state.WorktreeBase != "" {
				allInvolvedBranches[state.WorktreeBase] = true
			}
			if state == nil || state.Parent == e.trunk || allInvolvedBranches[state.Parent] {
				break
			}
			allInvolvedBranches[state.Parent] = true
			current = state.Parent
		}
	}
	// Also include trunk
	involvedBranchNames := append(slices.Collect(maps.Keys(allInvolvedBranches)), e.trunk)
	e.mu.RUnlock()

	// Keep each value paired with the version read alongside it. A separate
	// ref listing could pair stale metadata with a concurrent writer’s SHA.
	metadata := e.metadata.ReadMetadata(ctx, involvedBranchNames...)
	revMap, _ := e.git.ReadRevisions(ctx, involvedBranchNames...).ValuesAndErrors()
	return metadata.Values(), revMap, metadata.Versions
}

// A deleted --from branch has no safe replacement. Hold its whole
// worktree even when only a descendant was selected for replay.
func (e *engineImpl) missingBaseHolds(ctx context.Context, metadata MetaMap, revisions RevisionMap) map[string]string {
	var topology *StackSnapshot
	var holds map[string]string
	for anchor, meta := range metadata {
		base := meta.GetWorktreeBase()
		if base == "" || base == e.trunk || meta.GetBranchType() != git.BranchTypeWorktreeAnchor {
			continue
		}
		if revisions[base] != "" && e.BranchNames().Contains(base) {
			continue
		}
		if topology == nil {
			topology = e.StackSnapshot(ctx, SortStrategyAlphabetical)
			holds = make(map[string]string)
		}
		reason := MissingWorktreeBaseReason(base, anchor)
		for _, name := range topology.Subtree(anchor) {
			holds[name] = reason
		}
	}
	return holds
}

func (e *engineImpl) restackBranches(ctx context.Context, branches Branches, prepared *PreparedRestack, progress RestackBranchProgressFunc) (RestackBatchResult, error) {
	// Validated restacks apply parent metadata directly from the plan to reuse
	// dry-run rebase commits. Validate all of those moves as one final graph so
	// this fast path observes the same linear-stack constraint as SetParent.
	if prepared != nil && e.linearStacks {
		moves := make([]BranchParentMove, 0, len(branches))
		for _, branch := range branches {
			item := prepared.steps[branch.Name()].item
			if item.Reparented {
				moves = append(moves, BranchParentMove{Branch: item.Branch, NewParent: item.NewParent})
			}
		}
		if err := e.validateLinearParentMoves(ctx, moves); err != nil {
			return RestackBatchResult{}, err
		}
	}

	if err := ctx.Err(); err != nil {
		return RestackBatchResult{RemainingBranches: branches.Names()}, err
	}

	// Save current branch to restore after restacking
	originalBranch := e.CurrentBranch(ctx)
	var originalRev string
	if originalBranch == nil {
		originalRev, _ = e.git.ReadRevisions(ctx, "HEAD").One()
	}

	// Finish any branch already in progress, including detached replay and
	// checkout restoration. Honor cancellation before starting the next one.
	applyCtx := context.WithoutCancel(ctx)
	defer func() {
		if originalBranch != nil {
			_ = e.CheckoutBranch(applyCtx, *originalBranch)
		} else if originalRev != "" {
			_ = e.git.CheckoutDetached(applyCtx, originalRev)
		}
	}()

	// 1. Collect all the data required for the restack (in bulk)
	allMeta, allRevisions, metaRefSHAs := e.collectRestackData(ctx, branches.Names())

	// Check the entire selection before moving any ref. A parent can
	// advance independently of the branch that was replayed onto it.
	if err := ctx.Err(); err != nil {
		return RestackBatchResult{RemainingBranches: branches.Names()}, err
	}
	if prepared != nil {
		for _, branch := range branches {
			name := branch.Name()
			step := prepared.steps[name]
			if allRevisions[name] != step.expectedTip {
				return RestackBatchResult{}, fmt.Errorf("branch %s changed after rebase validation, retry restack", name)
			}
			parent := step.item.NewParent
			if step.expectedParent == "" || allRevisions[parent] != step.expectedParent {
				return RestackBatchResult{}, fmt.Errorf("parent %s changed since restack planning, retry restack", parent)
			}
		}
	}

	checkouts, err := git.InspectRestackCheckouts(ctx, e.git)
	if err != nil {
		return RestackBatchResult{}, err
	}

	applyingBranches := make(BranchNameSet, len(branches))
	for _, branch := range branches {
		applyingBranches[branch.Name()] = true
	}
	snap := &restackSnapshot{
		meta: allMeta, revs: allRevisions, metaRefSHAs: metaRefSHAs,
		checkouts: checkouts, applyingBranches: applyingBranches,
	}

	e.prepareRestackBlobs(ctx, branches, prepared, snap)

	// 2. Apply the restack changes
	results := make(map[string]RestackBranchResult)
	needsRebuild := false
	squashCache := git.NewSquashMergeCache()

	holds := e.missingBaseHolds(ctx, allMeta, allRevisions)
	var remaining []string
	for i, branch := range branches {
		if ctx.Err() != nil {
			remaining = branches[i:].Names()
			break
		}
		branchName := branch.Name()
		var result RestackBranchResult
		var err error
		if reason := holds[branchName]; reason != "" {
			result = RestackBranchResult{Result: RestackUnneeded, HeldBy: reason}
		} else if prepared != nil {
			result, err = e.applyPreparedStep(applyCtx, branch, prepared.steps[branchName], snap)
		} else {
			result, err = e.restackBranch(applyCtx, branch, snap, squashCache)
		}
		if _, held := errors.AsType[*git.WorktreeHeldError](err); held {
			result = RestackBranchResult{Result: RestackUnneeded, HeldBy: snap.checkouts.HoldReason(branchName)}
			err = nil
		}
		if err == nil && result.Result == RestackDone {
			result.PreviousRev = snap.revs[branchName]
		}
		results[branchName] = result

		if err == nil && progress != nil {
			progress(branch, result)
		}

		if err == nil && result.Result == RestackDone && result.NewRev != "" {
			// Update the revision map with the new SHA for downstream branches
			// in the batch. The new SHA was already computed inside restackBranch
			// / applyBranchAndMetadata — using it here avoids a per-branch
			// GetRevision subprocess. For RestackUnneeded we leave the map alone
			// because the branch's SHA didn't change and allRevisions already
			// holds the pre-restack value from ReadRevisions.
			if snap.revs == nil {
				snap.revs = make(RevisionMap)
			}
			snap.revs[branchName] = result.NewRev
		}

		if err != nil || result.Result == RestackConflict {
			batch := RestackBatchResult{
				Moves:             checkouts.Moves(),
				ConflictBranch:    branchName,
				RebasedBranchBase: result.RebasedBranchBase,
				RemainingBranches: branches[i+1:].Names(),
				Results:           results,
			}
			if needsRebuild {
				if rebuildErr := e.rebuild(applyCtx); rebuildErr != nil {
					return batch, errors.Join(err, fmt.Errorf("failed to rebuild after partial batch restack: %w", rebuildErr))
				}
			}
			return batch, err
		}

		if result.Result == RestackDone {
			needsRebuild = true
		}
	}

	batch := RestackBatchResult{Results: results, RemainingBranches: remaining, Moves: checkouts.Moves()}
	if needsRebuild {
		if err := e.rebuild(applyCtx); err != nil {
			return batch, fmt.Errorf("failed to rebuild after batch restack: %w", err)
		}
	}
	return batch, ctx.Err()
}

// ContinueRebase continues an in-progress rebase
func (e *engineImpl) ContinueRebase(ctx context.Context, spec ContinueRebaseSpec) (ContinueRebaseResult, error) {
	branchName := spec.Branch
	rebasedBranchBase := spec.RebasedBranchBase
	expectedBranchRevision := spec.ExpectedBranchRevision
	// Call git rebase --continue
	result, err := e.git.RebaseContinue(ctx)
	if err != nil {
		return ContinueRebaseResult{Result: int(git.RebaseConflict), BranchName: branchName, RerereResolvedCount: result.RerereResolvedCount}, err
	}

	if result.Result == git.RebaseConflict {
		return ContinueRebaseResult{Result: int(git.RebaseConflict), BranchName: branchName, RerereResolvedCount: result.RerereResolvedCount}, nil
	}

	// Get the new rebased SHA
	newRev, err := e.git.ReadRevisions(ctx, "HEAD").One()
	if err != nil {
		return ContinueRebaseResult{BranchName: branchName}, fmt.Errorf("failed to get new revision after rebase: %w", err)
	}

	// Update the branch reference to the new rebased commit
	if expectedBranchRevision == "" {
		expectedBranchRevision, err = e.git.ReadRevisions(ctx, branchName).One()
		if err != nil {
			return ContinueRebaseResult{BranchName: branchName}, fmt.Errorf("failed to get expected branch revision for %s: %w", branchName, err)
		}
	}
	// Moving the ref is only half the operation: a worktree holding this branch
	// is still on the pre-rebase content, and `git status` there reports the
	// rebased commit's files as deleted — which the next `stackit modify -a` in
	// that worktree commits, silently reverting the rebase. restackBranch resets
	// the branch's worktree for exactly this reason; the continue path moved its
	// ref without doing so.
	//
	// Resolved before the ref moves; see branchWorktreeResetTarget for why.
	reset := e.branchWorktreeResetTarget(ctx, branchName)
	var held *git.HeldCheckout
	if reset.HeldPath != "" && rebasedBranchBase != "" {
		// A failed inspection must not lose the resolution. Without proof
		// of what was left in place, abort will continue to refuse.
		held, _ = git.InspectHeldCheckout(ctx, reset.HeldPath, branchName, expectedBranchRevision)
	}

	// Once the ref moves, cancellation must not strand its checkout.
	if err := ctx.Err(); err != nil {
		return ContinueRebaseResult{BranchName: branchName}, err
	}
	ctx = context.WithoutCancel(ctx)

	move := git.BranchRefUpdate{Branch: branchName, NewRevision: newRev, ExpectedOld: expectedBranchRevision}
	err = e.git.UpdateBranchRefCAS(ctx, move)
	if err != nil {
		return ContinueRebaseResult{BranchName: branchName}, fmt.Errorf("failed to update branch reference %s: %w", branchName, err)
	}

	if reset.ResetPath != "" {
		if err := git.RefreshRestackCheckout(ctx, e.git, reset.ResetPath, move); err != nil {
			return ContinueRebaseResult{BranchName: branchName}, err
		}
	}

	// Update metadata
	var published *git.RestackMove
	if rebasedBranchBase != "" {
		meta, err := e.updateParentRevision(ctx, branchName, rebasedBranchBase)
		if err != nil {
			return ContinueRebaseResult{BranchName: branchName}, fmt.Errorf("failed to update metadata: %w", err)
		}
		if reset.ResetPath != "" || held != nil {
			published = &git.RestackMove{
				Before: move.ExpectedOld, After: move.NewRevision, Path: reset.ResetPath, Held: held,
				MetadataBefore: meta.OldSHA, MetadataAfter: meta.NewSHA,
			}
		}
	}

	// Rebuild to refresh cache
	if err := e.rebuild(ctx); err != nil {
		return ContinueRebaseResult{}, fmt.Errorf("failed to rebuild after continue: %w", err)
	}

	return ContinueRebaseResult{
		Result:              int(git.RebaseDone),
		BranchName:          branchName,
		RerereResolvedCount: result.RerereResolvedCount,
		UnresetWorktree:     reset.HeldPath,
		UnresetReason:       reset.HeldReason,
		RestackMove:         published,
		BranchUpdate:        move,
	}, nil
}

// Rebase rebases a branch onto another branch
func (e *engineImpl) Rebase(ctx context.Context, spec git.RebaseSpec) (RestackResult, error) {
	gitResult, err := e.git.Rebase(ctx, spec)
	if err != nil {
		return RestackConflict, err
	}

	if gitResult.Result == git.RebaseConflict {
		return RestackConflict, nil
	}

	return RestackDone, nil
}
