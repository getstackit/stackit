package engine

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/git"
)

// PlanRestack builds the rebase specs and branch decisions for a restack.
// Branches that are locked or provably up to date are reported in
// PlannedResults so callers can skip validation worktrees for them.
// Every requested branch gets a decision. A failed inspection invalidates
// the whole plan because later branches may depend on the missing decision.
func (e *engineImpl) PlanRestack(ctx context.Context, branches Branches) (*RestackPlan, error) {
	plan := &RestackPlan{
		Specs:          make([]RebaseSpec, 0, len(branches)),
		BranchMap:      make(BranchNameSet),
		ApplyMap:       make(BranchNameSet),
		PlannedResults: make(map[string]RestackBranchResult),
		Items:          make(map[string]RestackPlanItem),
	}
	squashCache := git.NewSquashMergeCache()
	// Planning never changes refs or PR metadata. Reuse landing decisions when
	// a branch is visited first as work and later as another branch's ancestor.
	// Application keeps using fresh checks across mutations.
	landedResults := make(map[[2]string]bool)
	landed := func(branch, target string) bool {
		key := [2]string{branch, target}
		if value, ok := landedResults[key]; ok {
			return value
		}
		value := e.branchLanded(ctx, branch, target, squashCache)
		landedResults[key] = value
		return value
	}

	// Resolve metadata and revisions for the branches, their tracked ancestors,
	// and trunk in two batched reads instead of per-branch git calls. Planning
	// is read-only, so the snapshot stays valid for the whole loop.
	metaMap, revMap, _ := e.collectRestackData(ctx, branches.Names())
	ancestryRanges := make([]git.RevRange, 0, len(branches))
	remoteRefs := make([]string, 0)
	for _, branch := range branches {
		name := branch.Name()
		if branch.IsFrozen() {
			remoteRefs = append(remoteRefs, e.git.GetRemote(ctx)+"/"+name)
			continue
		}
		if branch.IsWorktreeAnchor() || branch.IsLocked() {
			continue
		}
		meta := metaMap[name]
		if meta != nil && meta.GetParentBranchRevision() != nil && revMap[name] != "" {
			base := *meta.GetParentBranchRevision()
			if base != "" {
				ancestryRanges = append(ancestryRanges, git.RevRange{Base: base, Head: revMap[name]})
			}
		}
	}
	plan.ancestry = e.git.ReadAncestry(ctx, ancestryRanges...)
	remoteRevs := e.git.ReadRevisions(ctx, remoteRefs...)

	planner := restackPlanner{
		engine: e, plan: plan, metadata: metaMap, revisions: revMap,
		remoteRevisions: remoteRevs, landed: landed,
	}
	for _, branch := range branches {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item, err := planner.branch(ctx, branch)
		if err != nil {
			return nil, fmt.Errorf("cannot plan restack for %s: %w", branch.Name(), err)
		}
		planner.add(ctx, item)
	}

	return plan, nil
}

// ProvesAncestry reports whether planning established that Base is an ancestor
// of Head. Callers must supply freshly resolved commit IDs for both ends.
func (p *RestackPlan) ProvesAncestry(rr git.RevRange) bool {
	if p == nil {
		return false
	}
	ancestor, err := p.ancestry.Get(rr.String())
	return err == nil && ancestor
}

// restackPlanner owns the read-only planning snapshot and all derived indexes.
// It is discarded before application, which must recheck mutable repository state.
type restackPlanner struct {
	engine          *engineImpl
	plan            *RestackPlan
	metadata        MetaMap
	revisions       RevisionMap
	remoteRevisions git.ReadResults[string]
	landed          func(string, string) bool
}

func (p *restackPlanner) add(ctx context.Context, item RestackPlanItem) {
	p.plan.Items[item.Branch] = item
	if item.Action == RestackPlanSkip {
		p.plan.PlannedResults[item.Branch] = item.SkipResult
		return
	}
	p.plan.ApplyMap[item.Branch] = true
	if item.Action == RestackPlanApplyAnchor || item.Action == RestackPlanApplyFrozen {
		// A moved anchor or frozen branch has to invalidate its children
		// exactly like any other moved parent. Without this they stay "up
		// to date" against the parent's previous tip, so their recorded
		// parent revision never catches up and every consumer reading it
		// keeps drifting. For frozen this matters when the remote ref
		// advanced: the branch hard-resets to the remote SHA, and its
		// children must follow in the same pass.
		p.plan.BranchMap[item.Branch] = true
	}
	if item.Action == RestackPlanApplyValidated {
		specNewParent := item.NewParent
		// Anchor and frozen parents move to a known TargetRev at apply
		// time; validate their children against that revision, not the
		// parent's current (stale) ref.
		if parentItem, ok := p.plan.Items[item.NewParent]; ok && parentItem.TargetRev != "" {
			specNewParent = parentItem.TargetRev
		} else if p.engine.IsWorktreeAnchor(p.engine.GetBranch(item.NewParent)) && item.ParentRev != "" {
			if parentRev, err := p.engine.planRev(ctx, p.revisions, item.NewParent); err == nil && parentRev != item.ParentRev {
				specNewParent = item.ParentRev
			}
		}
		p.plan.Specs = append(p.plan.Specs, RebaseSpec{
			Branch:      item.Branch,
			NewParent:   specNewParent,
			OldUpstream: item.OldUpstream,
		})
		p.plan.BranchMap[item.Branch] = true
	}
}

func skippedRestack(branch string, result RestackBranchResult) RestackPlanItem {
	return RestackPlanItem{Branch: branch, Action: RestackPlanSkip, SkipResult: result}
}

func anchorRestack(branch, trunk, revision string) RestackPlanItem {
	return RestackPlanItem{Branch: branch, Action: RestackPlanApplyAnchor,
		NewParent: trunk, ParentRev: revision, TargetRev: revision}
}

func frozenRestack(branch, parent, parentRevision, remoteRevision string) RestackPlanItem {
	return RestackPlanItem{Branch: branch, Action: RestackPlanApplyFrozen,
		NewParent: parent, ParentRev: parentRevision, TargetRev: remoteRevision}
}

// branch derives one decision without mutating the plan's indexes.
func (p *restackPlanner) branch(ctx context.Context, branch Branch) (RestackPlanItem, error) {
	e := p.engine
	branchName := branch.Name()
	item := RestackPlanItem{Branch: branchName, Action: RestackPlanApplyValidated}

	lockReason := e.GetLockReason(branch)
	if lockReason.IsLocked() && lockReason != LockReasonDraining {
		return skippedRestack(branchName, RestackBranchResult{
			Result:     RestackUnneeded,
			LockReason: lockReason,
		}), nil
	}

	parent := branch.Parent()
	parentName := e.trunk
	e.mu.RLock()
	state := e.readState(branchName)
	e.mu.RUnlock()
	if state != nil && state.Parent != "" {
		parentName = state.Parent
	}
	if parent != nil {
		parentName = parent.Name()
		if _, err := e.planRev(ctx, p.revisions, parentName); err != nil {
			if ancestors, ancestorErr := e.FindMostRecentTrackedAncestors(ctx, branchName); ancestorErr == nil && len(ancestors) > 0 {
				parentName = ancestors[0]
			} else {
				parentName = e.trunk
			}
		}
	}

	// Worktree anchors are handled before the landed check below. An anchor
	// holds no commits of its own -- it marks where trunk was when the worktree
	// was created -- so it is always an ancestor of trunk and the landed check
	// would always skip it. Skipping it means it never fast-forwards, and every
	// consumer that measures a child against its recorded parent (restack
	// ranges, tree commit counts and diffs) drifts further from reality with
	// each trunk advance.
	if branch.IsWorktreeAnchor() {
		trunkRev, err := e.planRev(ctx, p.revisions, e.trunk)
		if err != nil {
			return item, fmt.Errorf("resolve %s: %w", e.trunk, err)
		}
		anchorRev, err := e.planRev(ctx, p.revisions, branchName)
		if err != nil {
			return item, fmt.Errorf("resolve %s: %w", branchName, err)
		}
		if anchorRev == trunkRev {
			return skippedRestack(branchName, RestackBranchResult{Result: RestackUnneeded}), nil
		}
		return anchorRestack(branchName, e.trunk, trunkRev), nil
	}

	// If this branch has already landed, do not rebase it during restack. This
	// covers merged PR metadata for all GitHub methods, plus Git-detected merge,
	// rebase, and multi-commit squash histories on trunk even when the merged
	// branch has no stackit PR metadata.
	if p.landed(branchName, parentName) {
		return skippedRestack(branchName, RestackBranchResult{Result: RestackUnneeded}), nil
	}

	if branch.IsFrozen() {
		parentRev, err := e.planRev(ctx, p.revisions, parentName)
		if err != nil {
			return item, fmt.Errorf("resolve %s: %w", parentName, err)
		}
		// A frozen branch without a remote tip stays put. Failed reads
		// yield the zero value, including an unpublished branch.
		remoteSha, _ := p.remoteRevisions.Get(e.git.GetRemote(ctx) + "/" + branchName)
		if remoteSha == "" {
			return skippedRestack(branchName, RestackBranchResult{Result: RestackUnneeded, Frozen: true}), nil
		}
		localSha, err := e.planRev(ctx, p.revisions, branchName)
		if err != nil {
			return item, fmt.Errorf("resolve %s: %w", branchName, err)
		}
		if localSha == remoteSha {
			return skippedRestack(branchName, RestackBranchResult{Result: RestackUnneeded, Frozen: true}), nil
		}
		return frozenRestack(branchName, parentName, parentRev, remoteSha), nil
	}

	e.mu.RLock()
	needsReparent := state != nil && e.shouldReparentBranchWithLanded(state.Parent, p.metadata, p.landed)
	if needsReparent {
		item.Reparented = true
		item.OldParent = state.Parent
		parentName = e.findNearestValidAncestorWithLanded(branchName, p.metadata, p.landed)
	}
	e.mu.RUnlock()
	item.NewParent = parentName

	meta := p.metadata[branchName]
	if meta == nil {
		var err error
		meta, err = e.metadata.ReadMetadata(ctx, branchName).One()
		if err != nil {
			return item, fmt.Errorf("read metadata: %w", err)
		}
	}

	oldParentRev := ""
	if rev := meta.GetParentBranchRevision(); rev != nil {
		oldParentRev = *rev
	}

	// A worktree anchor is never the branch's real rebase base: children of an
	// anchor are rebased onto trunk's tip below. Measure the other end of the
	// range against trunk too, or the two ends sit on different bases. The
	// anchor's recorded revision goes stale as soon as trunk advances, and the
	// is-ancestor check below cannot detect that: a stale anchor revision is an
	// ancestor of trunk, so it stays an ancestor of a branch sitting on trunk.
	// Trusting it keeps every trunk commit since the anchor was created inside
	// the replay range.
	rebaseBase := parentName
	if e.IsWorktreeAnchor(e.GetBranch(parentName)) {
		rebaseBase = e.trunk
		oldParentRev = ""
	}

	if oldParentRev != "" {
		key := (git.RevRange{Base: oldParentRev, Head: p.revisions[branchName]}).String()
		isAncestor, err := p.plan.ancestry.Get(key)
		if err != nil {
			isAncestor, err = e.git.IsAncestor(ctx, oldParentRev, branchName)
		}
		if err != nil {
			isAncestor = false
		}
		if !isAncestor {
			oldParentRev = ""
		}
	}
	if oldParentRev == "" {
		mergeBase, err := e.git.GetMergeBase(ctx, branchName, rebaseBase)
		if err != nil {
			return item, err
		}
		oldParentRev = mergeBase
	}
	item.OldUpstream = oldParentRev

	parentRev, err := e.planRev(ctx, p.revisions, parentName)
	if err != nil {
		return item, fmt.Errorf("resolve %s: %w", parentName, err)
	}
	if e.IsWorktreeAnchor(e.GetBranch(parentName)) {
		trunkRev, err := e.planRev(ctx, p.revisions, e.trunk)
		if err != nil {
			return item, fmt.Errorf("resolve %s: %w", e.trunk, err)
		}
		if parentRev != trunkRev {
			parentRev = trunkRev
		}
	}
	item.ParentRev = parentRev

	// A branch can already sit exactly on its parent's tip (parentRev ==
	// oldParentRev) while its recorded parent revision has still drifted —
	// never set, stale from manual git operations, or (for a worktree
	// anchor's children) resolved to trunk while the metadata still holds
	// whatever the anchor pointed at. A branch that needs no rebase never
	// reaches a path that rewrites its metadata on its own, so a drifted
	// record can never catch up by itself — it just keeps drifting, and
	// everything that reads it (tree commit counts and diffs, "restack
	// suggested") drifts with it.
	//
	// The two needs are handled separately rather than folded into one
	// rebase: a branch that is not actually based where it should be gets a
	// real rebase, but a branch that's already correctly based only gets its
	// metadata corrected. Rebasing purely to fix the record would replay the
	// branch's own commits onto themselves, minting a fresh SHA on every
	// restack for no content change — forcing unnecessary force-pushes, CI
	// re-runs, and detached review comments.
	recordedRev := ""
	if rev := meta.GetParentBranchRevision(); rev != nil {
		recordedRev = *rev
	}
	correctlyBased := parentRev == oldParentRev
	skippable := !p.plan.BranchMap.Contains(parentName) && !item.Reparented
	switch {
	case correctlyBased && oldParentRev == recordedRev && skippable:
		return skippedRestack(branchName, RestackBranchResult{
			Result:            RestackUnneeded,
			RebasedBranchBase: parentRev,
		}), nil
	case correctlyBased && skippable:
		item.Action = RestackPlanApplyMetadataRefresh
	}
	return item, nil
}

// planRev returns a branch's revision from the batch-resolved snapshot,
// falling back to an individual read on a miss.
func (e *engineImpl) planRev(ctx context.Context, revMap RevisionMap, name string) (string, error) {
	if rev, ok := revMap.Rev(name); ok {
		return rev, nil
	}
	return e.GetBranch(name).Revision(ctx)
}
