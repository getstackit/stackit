package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/getstackit/stackit/internal/git"
)

const (
	reflogRestack       = "stackit: restack"
	reflogRestackFrozen = "stackit: restack (frozen)"
	reflogRestackAnchor = "stackit: restack (anchor)"
)

// commitRestack is the only branch publication step in a restack. Prepare
// all objects before moving either ref and use the pre-move checkout snapshot.
// After the transaction commits, even a reset failure must leave the metadata
// store aware of the new version.
func (e *engineImpl) commitRestack(ctx context.Context, snap *restackSnapshot, move git.BranchRefUpdate, meta *git.Meta, reflog string, guard git.RefUpdate) error {
	name := move.Branch
	if err := snap.checkouts.Commit(ctx, e.metadata, git.RestackUpdate{
		Move: move, PreviousMetadataSHA: snap.metaRefSHAs[name], Reflog: reflog,
		Metadata: meta, Guard: guard,
	}); err != nil {
		return err
	}
	if snap.meta != nil {
		snap.meta[name] = meta
	}
	return nil
}

// branchWorktreeResetTarget resolves the worktree holding branchName and
// reports whether it is safe to reset once the branch's ref moves. It is the
// one-off equivalent of the batch checkout inspection for paths that
// move a single ref outside a restack pass.
//
// This MUST be called before the ref moves. Asking afterwards compares the
// worktree's now-stale content against its own new ref, which always reads as
// dirty and silently disables the reset — the same trap commitRestack
// documents for the batch path.
//
// Best-effort: a worktree that cannot be inspected is left alone, since a reset
// is what would discard uncommitted work.
//
// Declining to reset is not a silent outcome. The ref still moves, so that
// worktree is left holding pre-move content under a moved ref — the divergence
// the user's next `stackit modify -a` commits as a deletion. The reason is
// returned so the caller can say so; see worktreeResetDecision.
func (e *engineImpl) branchWorktreeResetTarget(ctx context.Context, branchName string) worktreeResetDecision {
	worktrees, err := e.git.ListWorktrees(ctx)
	if err != nil {
		return worktreeResetDecision{}
	}
	worktreePath := worktrees.PathForBranch(branchName)
	if worktreePath == "" {
		return worktreeResetDecision{}
	}
	dirty, err := e.git.WorktreeHasTrackedChanges(ctx, worktreePath)
	switch {
	case err != nil:
		return worktreeResetDecision{HeldPath: worktreePath, HeldReason: fmt.Sprintf("it could not be inspected: %v", err)}
	case dirty:
		return worktreeResetDecision{HeldPath: worktreePath, HeldReason: "it has uncommitted changes"}
	}
	// Tracked changes are not the only thing a reset destroys.
	// WorktreeHasTrackedChanges deliberately ignores untracked files, so it
	// cannot see the one case `git reset --hard` does overwrite them: an
	// untracked file sitting at a path the incoming tree also contains. That
	// file was never in git, so there is no reflog or stash to recover it from.
	// The batch path guards this through CheckIncoming; this one-off
	// path has to ask the same question.
	switch collides, known := e.UntrackedCollision(ctx, branchName, worktreePath); {
	case !known:
		return worktreeResetDecision{HeldPath: worktreePath, HeldReason: "its untracked files could not be inspected"}
	case collides:
		return worktreeResetDecision{HeldPath: worktreePath, HeldReason: "an untracked file there would be overwritten"}
	}
	return worktreeResetDecision{ResetPath: worktreePath}
}

// worktreeResetDecision is the outcome of branchWorktreeResetTarget: either a
// worktree that is safe to reset once the ref moves, or one that was left
// diverged and why. Both are empty when no worktree holds the branch.
type worktreeResetDecision struct {
	ResetPath  WorktreePath
	HeldPath   WorktreePath
	HeldReason string
}

// restackSnapshot bundles the branch-keyed state captured once per restack
// pass so per-branch steps don't re-read metadata, revisions, worktrees, or
// metadata-ref SHAs from git. It is mutated in place as branches are rebased
// so later branches in the same pass observe the updated values.
type restackSnapshot struct {
	meta MetaMap
	// revs is a read-through cache, not a source of truth. Read it via
	// engineImpl.branchRev rather than indexing it: a miss yields "", and an
	// empty SHA passed as a RefUpdate's OldSHA silently disables the
	// compare-and-swap in UpdateRefs, turning a lost-update guard into a
	// blind overwrite. Never use a cached revision as a RefUpdate's *NewSHA* —
	// staleness there is not caught by the compare-and-swap and writes a wrong
	// value rather than failing.
	revs        RevisionMap
	checkouts   git.RestackCheckouts
	metaRefSHAs MetadataSHAMap
	// applyingBranches is the subset this restack pass will actually move. A
	// held ancestor only blocks a validated child when it is in this set: then
	// the child's plan may name the ancestor's would-be target SHA even though
	// its ref was held back. A dirty current branch already amended by modify or
	// squash is not being applied here, so descendants may safely use its
	// current ref.
	applyingBranches BranchNameSet
}

// Ordinary replays may need to check out the parent before the final
// commit exists. Frozen branches go straight to their remote tip. Commit
// always verifies the actual target, even after a successful preflight.
func (e *engineImpl) holdBranchInOwnWorktree(ctx context.Context, branch Branch, snap *restackSnapshot) string {
	name := branch.Name()
	if reason := snap.checkouts.HoldReason(name); reason != "" || !snap.checkouts.HasUntracked(name) {
		return reason
	}
	if e.IsFrozen(branch) && !e.IsWorktreeAnchor(branch) {
		return ""
	}
	e.mu.RLock()
	parent := e.trunk
	if state := e.readState(name); state != nil && state.Parent != "" {
		parent = state.Parent
	}
	e.mu.RUnlock()
	revision, err := e.GetBranch(parent).Revision(ctx)
	if err != nil {
		revision = ""
	}
	return snap.checkouts.CheckIncoming(ctx, name, revision)
}

// holdBranch is the hold decision for the validated-plan application path: an
// ancestor already held, or this branch's own worktree holding something the
// incoming tree would destroy. A validated plan applies a parent's would-be
// target SHA, so applying a child after holding its parent would record a
// parent revision the child cannot actually be based on.
// It returns the reason the branch is held, or "" when it is free to move.
func (e *engineImpl) holdBranch(ctx context.Context, branch Branch, snap *restackSnapshot, incoming string) string {
	if reason := e.branchHeldBack(branch, snap); reason != "" {
		return reason
	}
	return snap.checkouts.CheckIncoming(ctx, branch.Name(), incoming)
}

// branchHeldBack returns why branch cannot move — its own worktree, or a held
// ancestor this pass is also applying — or "" when nothing holds it.
func (e *engineImpl) branchHeldBack(branch Branch, snap *restackSnapshot) string {
	start := branch.Name()
	current := start
	visited := make(map[string]bool)
	// Metadata should be acyclic, but cap the walk as a second line of defense
	// against malformed or concurrently changing parent metadata — a parent
	// loop here would hang the whole restack pass. See GetStackRootForBranch,
	// which guards its own walk the same way.
	trunk := e.Trunk().Name()
	maxSteps := e.BranchNames().Len() + 1
	for range maxSteps {
		if current == "" || current == trunk {
			return ""
		}
		if visited[current] {
			// A cycle means the metadata cannot be trusted to say what this
			// branch is stacked on, so no ref move is safe: hold it.
			return "its recorded parent chain contains a cycle, so what it is stacked on cannot be determined"
		}
		visited[current] = true
		if reason := snap.checkouts.HoldReason(current); reason != "" && snap.applyingBranches.Contains(current) {
			if current == start {
				return reason
			}
			return fmt.Sprintf("its ancestor %s is held back: %s", current, reason)
		}
		e.mu.RLock()
		state := e.readState(current)
		e.mu.RUnlock()
		if state == nil || state.Parent == "" {
			return ""
		}
		current = state.Parent
	}
	// Ran out of steps without reaching trunk: the chain is longer than the
	// branch count allows, so treat it as untrustworthy too.
	return "its recorded parent chain never reaches trunk, so what it is stacked on cannot be determined"
}

// branchRev returns branch's revision from the pass snapshot, falling back to a
// live read when it isn't cached.
//
// This exists so the fallback can't be forgotten. Indexing snap.revs directly
// yields "" for an absent branch, and an empty OldSHA makes UpdateRefs skip
// its compare-and-swap entirely — the lost-update hole #1487 closed. Routing
// every cached revision read through here keeps that a single decision rather
// than one repeated at each call site.
//
// Only safe for values used as a compare-and-swap operand or a comparison: if
// the cached SHA is stale the swap fails, which is noisy but correct. A value
// being *written* (a RefUpdate's NewSHA) must be read live — see
// restackWorktreeAnchor.
func (e *engineImpl) branchRev(ctx context.Context, snap *restackSnapshot, branch Branch) (string, error) {
	if rev, ok := snap.revs.Rev(branch.Name()); ok && rev != "" {
		return rev, nil
	}
	return branch.Revision(ctx)
}

// anchorTarget resolves the upstream independently of the ownership graph.
func (e *engineImpl) anchorTarget(base string, landed func(string, string) bool) string {
	if base == "" || base == e.trunk || landed(base, e.trunk) {
		return e.trunk
	}
	return base
}

const anchorCommitHold = "its local commits need a child branch at the anchor's tip"

// anchorMoveGuard permits clearing local commits from a marker when another
// branch still carries its tip. The ref transaction verifies that protection.
func (e *engineImpl) anchorMoveGuard(ctx context.Context, name string, meta *git.Meta, anchorRev, targetRev string) (git.RefUpdate, bool, error) {
	if recorded := meta.GetParentBranchRevision(); recorded != nil && *recorded == anchorRev {
		return git.RefUpdate{}, true, nil
	}
	if contained, err := e.git.IsAncestor(ctx, anchorRev, targetRev); err != nil || contained {
		return git.RefUpdate{}, contained, err
	}
	children, revisions := e.anchorChildren(ctx, name)
	for _, child := range children {
		if e.GetBranch(child).IsFrozen() {
			continue
		}
		childRev, err := revisions.Get(child)
		if err != nil {
			continue
		}
		if contained, err := e.git.IsAncestor(ctx, anchorRev, childRev); err != nil {
			return git.RefUpdate{}, false, err
		} else if contained {
			guard := git.RefUpdate{RefName: git.BranchRefName(child), OldSHA: childRev, VerifyOnly: true}
			return guard, true, nil
		}
	}
	return git.RefUpdate{}, false, nil
}

func (e *engineImpl) anchorChildren(ctx context.Context, name string) ([]string, git.ReadResults[string]) {
	e.mu.RLock()
	children := slices.Clone(e.state.childrenMap[name])
	e.mu.RUnlock()
	return children, e.git.ReadRevisions(ctx, children...)
}

// anchorUpstream excludes history inherited from the effective base. A
// child's recorded parent can include commits made directly on the marker,
// so only use it as a boundary when a reparent established that it landed.
func (e *engineImpl) anchorUpstream(ctx context.Context, branch, target string, child, marker *git.Meta, recorded string, landed bool) (string, error) {
	base, err := e.git.GetMergeBase(ctx, branch, target)
	if err != nil {
		return "", err
	}
	if recorded != "" && (landed || child.GetLandedParentRevision() == recorded) {
		if beyond, err := e.git.IsAncestor(ctx, base, recorded); err != nil || beyond {
			return recorded, err
		}
	}
	history := append(child.GetWorktreeBaseHistory(), e.knownAnchorBases(marker)...)
	// The still-existing source can prove an inherited boundary even when
	// it landed by squash and the target is already trunk.
	if source := marker.GetWorktreeBase(); source != "" && source != e.trunk && source != target {
		history = append(history, source)
	}
	return e.inheritedBoundary(ctx, branch, base, history)
}

func (e *engineImpl) knownAnchorBases(marker *git.Meta) []string {
	history := marker.GetWorktreeBaseHistory()
	if previous := marker.GetLandedParentRevision(); previous != "" {
		history = append(history, previous)
	}
	if source := marker.GetWorktreeBase(); source != "" && source != e.trunk {
		if consumed := marker.GetParentBranchRevision(); consumed != nil && *consumed != "" {
			history = append(history, *consumed)
		}
	}
	return history
}

func (e *engineImpl) inheritedBoundary(ctx context.Context, branch, base string, history []string) (string, error) {
	for _, inherited := range history {
		shared, err := e.git.GetMergeBase(ctx, branch, inherited)
		if err != nil || shared == base {
			continue
		}
		beyond, err := e.git.IsAncestor(ctx, base, shared)
		if err != nil {
			return "", err
		}
		if beyond {
			base = shared
		}
	}
	return base, nil
}

func (e *engineImpl) restackedAnchorMetadata(ctx context.Context, name string, meta *git.Meta, target, before, revision string) (*git.Meta, error) {
	updated := meta.WithParentBranchRevision(&revision)
	if meta.GetWorktreeBase() == "" {
		return updated, nil
	}
	updated = updated.WithWorktreeBase(target)
	if consumed := meta.GetParentBranchRevision(); consumed != nil && meta.GetWorktreeBase() != target && target == e.trunk {
		updated = updated.WithLandedParentRevision(*consumed)
	}
	history := e.knownAnchorBases(meta)
	if len(history) == 0 {
		return updated, nil
	}
	if len(history) == 1 {
		if contained, _ := e.git.IsAncestor(ctx, history[0], revision); contained {
			return updated.WithWorktreeBaseHistory(nil), nil
		}
	}

	// Keep the exact inherited boundary still needed by each child. A
	// source tip beyond that boundary can disappear after the source is
	// rewritten, while the boundary itself remains in the child's history.
	_, revisions := e.anchorChildren(ctx, name)
	tips := append(slices.Collect(maps.Values(revisions.Values())), before)
	var retained []string
	for _, tip := range tips {
		base, err := e.git.GetMergeBase(ctx, tip, revision)
		if err != nil {
			return nil, err
		}
		boundary, err := e.inheritedBoundary(ctx, tip, base, history)
		if err != nil {
			return nil, err
		}
		if boundary != base && !slices.Contains(retained, boundary) {
			retained = append(retained, boundary)
		}
	}
	slices.Sort(retained)
	return updated.WithWorktreeBaseHistory(retained), nil
}

func restackedChildMetadata(meta *git.Meta, parentRev string, dependent bool) *git.Meta {
	updated := meta.WithParentBranchRevision(&parentRev)
	if dependent {
		return updated.WithWorktreeBaseHistory([]string{parentRev})
	}
	return updated.WithWorktreeBaseHistory(nil)
}

// restackWorktreeAnchor moves the marker and its recorded revision together.
func (e *engineImpl) restackWorktreeAnchor(
	ctx context.Context,
	branch Branch,
	snap *restackSnapshot,
) (result RestackBranchResult, handled bool, err error) {
	if !e.IsWorktreeAnchor(branch) {
		return RestackBranchResult{}, false, nil
	}
	branchName := branch.Name()

	base := snap.meta.Get(branchName).GetWorktreeBase()
	target := e.anchorTarget(base, func(name, trunk string) bool {
		return e.branchLanded(ctx, name, trunk, git.NewSquashMergeCache())
	})
	// Read the new ref value live. The CAS guards the old anchor only.
	targetRev, err := e.GetBranch(target).Revision(ctx)
	if err != nil {
		return RestackBranchResult{Result: RestackConflict}, true, fmt.Errorf("resolve worktree base %s: %w", target, err)
	}

	anchorRev, err := e.branchRev(ctx, snap, branch)
	if err != nil {
		return RestackBranchResult{Result: RestackConflict}, true, fmt.Errorf("failed to get anchor revision for %s: %w", branchName, err)
	}

	if anchorRev == targetRev && (base == "" || base == target) {
		return RestackBranchResult{Result: RestackUnneeded}, true, nil
	}

	meta, err := e.readMetadata(branchName)
	if err != nil {
		return RestackBranchResult{Result: RestackConflict}, true, fmt.Errorf("failed to read anchor metadata: %w", err)
	}
	guard, canMove, err := e.anchorMoveGuard(ctx, branchName, meta, anchorRev, targetRev)
	if err != nil {
		return RestackBranchResult{Result: RestackConflict}, true, err
	}
	if !canMove {
		return RestackBranchResult{Result: RestackUnneeded, HeldBy: anchorCommitHold}, true, nil
	}
	updated, err := e.restackedAnchorMetadata(ctx, branchName, meta, target, anchorRev, targetRev)
	if err != nil {
		return RestackBranchResult{Result: RestackConflict}, true, err
	}
	move := git.BranchRefUpdate{Branch: branchName, ExpectedOld: anchorRev, NewRevision: targetRev}
	if err := e.commitRestack(ctx, snap, move, updated, reflogRestackAnchor, guard); err != nil {
		return RestackBranchResult{Result: RestackConflict}, true, err
	}

	return RestackBranchResult{
		Result:            RestackDone,
		RebasedBranchBase: targetRev,
		NewRev:            targetRev,
	}, true, nil
}

// refreshRestackMetadata replaces both parts of the snapshot after a
// tracking or parent change made by this restack.
func (e *engineImpl) refreshRestackMetadata(ctx context.Context, snap *restackSnapshot, name string) error {
	record, err := e.metadata.ReadMetadata(ctx, name).Record(name)
	if err != nil {
		return fmt.Errorf("failed to read new metadata for %s: %w", name, err)
	}
	if snap.meta != nil {
		snap.meta[name] = record.Value
	}
	snap.metaRefSHAs[name] = record.SHA
	return nil
}

// restackBranch rebases a branch onto its parent
// If the parent has been merged/deleted, it will automatically reparent to the nearest valid ancestor.
// snap is the point-in-time state captured by the caller — passing it avoids
// spawning `git worktree list` and `git rev-parse <metadata ref>` per branch.
func (e *engineImpl) restackBranch(
	ctx context.Context,
	branch Branch,
	snap *restackSnapshot,
	squashCache *git.SquashMergeCache,
) (RestackBranchResult, error) {
	branchName := branch.Name()
	if e.IsTrunk(branch) {
		return RestackBranchResult{Result: RestackUnneeded}, nil
	}

	e.mu.RLock()
	state := e.readState(branchName)
	e.mu.RUnlock()

	var parent string
	tracked := state != nil
	if tracked {
		parent = state.Parent
	} else {
		// RESILIENCY: Try to auto-discover parent if branch is not tracked
		ancestors, err := e.FindMostRecentTrackedAncestors(ctx, branchName)
		if err == nil && len(ancestors) > 0 {
			parent = ancestors[0]
			// Auto-track the branch
			if err := e.TrackBranch(ctx, branchName, parent); err == nil {
				if err := e.refreshRestackMetadata(ctx, snap, branchName); err != nil {
					return RestackBranchResult{Result: RestackConflict}, err
				}
				tracked = true
			}
		}

		if !tracked {
			return RestackBranchResult{Result: RestackUnneeded}, fmt.Errorf("branch %s is not tracked", branchName)
		}
	}

	lockReason := e.GetLockReason(branch)
	if lockReason.IsLocked() && lockReason != LockReasonDraining {
		return RestackBranchResult{Result: RestackUnneeded, LockReason: lockReason}, nil
	}

	// Hold the branch back entirely when its worktree has uncommitted tracked
	// changes. Moving the ref is only half the operation: the worktree has to be
	// reset to match, and commitRestack deliberately refuses to do that
	// while there is work to lose. Doing the first half without the second
	// leaves the worktree on the old commit's content under a new ref, so
	// `git status` there reports the new commit's files as deleted and the next
	// `stackit modify -a` commits that deletion — silently reverting those files
	// inside the branch.
	//
	// The validated-plan path has a matching guard that also holds descendants:
	// it applies planned parent targets rather than the parent's current ref.
	// The ordinary rebase path only needs this branch's own hold, which keeps
	// modify and squash able to restack clean children after moving their dirty
	// current branch's ref.
	if reason := e.holdBranchInOwnWorktree(ctx, branch, snap); reason != "" {
		return RestackBranchResult{Result: RestackUnneeded, HeldBy: reason}, nil
	}

	// Handle anchors before the landed check so markers already reachable
	// from trunk can advance with it.
	if anchorResult, handled, err := e.restackWorktreeAnchor(ctx, branch, snap); handled {
		return anchorResult, err
	}

	if e.branchLanded(ctx, branchName, parent, squashCache) {
		return RestackBranchResult{Result: RestackUnneeded}, nil
	}

	if e.IsFrozen(branch) {
		// For frozen branches, we update via hard reset to remote instead of rebase
		remoteSha, err := e.git.ReadRevisions(ctx, e.git.GetRemote(ctx)+"/"+branchName).One()
		if err != nil {
			// If remote branch is not found, just skip restack
			return RestackBranchResult{Result: RestackUnneeded, Frozen: true}, nil //nolint:nilerr
		}
		if remoteSha == "" {
			return RestackBranchResult{Result: RestackUnneeded, Frozen: true}, nil
		}

		localSha, err := e.branchRev(ctx, snap, branch)
		if err != nil {
			return RestackBranchResult{Result: RestackConflict}, fmt.Errorf("failed to get local revision for frozen branch %s: %w", branchName, err)
		}
		if localSha != remoteSha {
			if reason := snap.checkouts.CheckIncoming(ctx, branchName, remoteSha); reason != "" {
				return RestackBranchResult{Result: RestackUnneeded, Frozen: true, HeldBy: reason}, nil
			}
			// Get parent revision for metadata update
			parentBranch := e.GetBranch(parent)
			parentRev, err := e.branchRev(ctx, snap, parentBranch)
			if err != nil {
				return RestackBranchResult{Result: RestackConflict}, fmt.Errorf("failed to get parent revision for %s: %w", branchName, err)
			}

			meta, err := e.readMetadata(branchName)
			if err != nil {
				return RestackBranchResult{Result: RestackConflict}, fmt.Errorf("failed to read frozen branch metadata: %w", err)
			}
			if parentRev != "" {
				meta = meta.WithParentBranchRevision(&parentRev)
			}
			move := git.BranchRefUpdate{Branch: branchName, ExpectedOld: localSha, NewRevision: remoteSha}
			if err := e.commitRestack(ctx, snap, move, meta, reflogRestackFrozen, git.RefUpdate{}); err != nil {
				return RestackBranchResult{Result: RestackConflict}, err
			}

			return RestackBranchResult{
				Result:            RestackDone,
				RebasedBranchBase: remoteSha,
				NewRev:            remoteSha,
			}, nil
		}

		return RestackBranchResult{Result: RestackUnneeded, Frozen: true}, nil
	}

	// Track reparenting info
	var reparented bool
	var oldParent string

	// Check if parent needs reparenting (merged, deleted, or has MERGED PR state)
	e.mu.RLock()
	needsReparent := e.shouldReparentBranch(ctx, parent, snap.meta, squashCache)
	e.mu.RUnlock()

	if needsReparent {
		oldParent = parent

		// Find nearest valid ancestor
		e.mu.RLock()
		newParent := e.findNearestValidAncestor(ctx, branchName, snap.meta, squashCache)
		e.mu.RUnlock()

		// Reparent to the nearest valid ancestor. DivergenceRecompute is
		// intentional: the old parent was merged/deleted, so SetParent's
		// shouldUpdateRevision logic correctly preserves the existing
		// divergence point when the old parent was merged into the new parent.
		// The subsequent restack then rebases the branch's own commits onto
		// the new parent.
		if err := e.SetParent(ctx, e.GetBranch(branchName), e.GetBranch(newParent), DivergenceRecompute); err != nil {
			return RestackBranchResult{Result: RestackConflict}, fmt.Errorf("failed to reparent %s to %s: %w", branchName, newParent, err)
		}
		parent = newParent
		reparented = true

		// Capture the old parent in merged history (best-effort, don't fail on error).
		// appendMergedDownstack reads fresh from disk and updates metaMap.
		_ = e.appendMergedDownstack(ctx, branchName, oldParent, snap.meta)

		if err := e.refreshRestackMetadata(ctx, snap, branchName); err != nil {
			return RestackBranchResult{Result: RestackConflict}, err
		}
	}

	// Get parent revision (needed for rebasedBranchBase even if restack is unneeded)
	parentBranch := e.GetBranch(parent)
	parentRev, err := e.branchRev(ctx, snap, parentBranch)
	if err != nil {
		return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: parentRev}, fmt.Errorf("failed to get parent revision: %w", err)
	}

	// A root may be replayed without its marker in the selection.
	rebaseBase := parent
	isAnchor := e.IsWorktreeAnchor(parentBranch)
	anchorMeta := snap.meta.Get(parent)
	landed := func(name, target string) bool { return e.branchLanded(ctx, name, target, squashCache) }
	if isAnchor {
		base := anchorMeta.GetWorktreeBase()
		rebaseBase = e.anchorTarget(base, landed)
		parentRev, err = e.GetBranch(rebaseBase).Revision(ctx)
		if err != nil {
			return RestackBranchResult{Result: RestackConflict}, err
		}
	}

	// Get metadata (read once to avoid duplicate disk I/O)
	meta := snap.meta.Get(branchName)
	if meta == nil {
		meta, err = e.readMetadata(branchName)
		if err != nil {
			return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: parentRev}, fmt.Errorf("failed to read metadata: %w", err)
		}
	}

	// Get oldParentRev from metadata (or use parentRev as default)
	oldParentRev := parentRev
	if meta.GetParentBranchRevision() != nil {
		oldParentRev = *meta.GetParentBranchRevision()
	}

	// RESILIENCY: If oldParentRev is no longer an ancestor of branchName,
	// or if it's empty, find the actual merge base. This handles cases where
	// the parent was amended or rebased outside of stackit, or where metadata
	// was set to a revision that was never actually an ancestor.
	// This check MUST run before the early-exit checks to match buildRebaseSpecs behavior.
	if oldParentRev != "" {
		if isAncestor, _ := e.git.IsAncestor(ctx, oldParentRev, branchName); !isAncestor {
			if mergeBase, err := e.git.GetMergeBase(ctx, branchName, rebaseBase); err == nil {
				oldParentRev = mergeBase
			}
		}
	} else {
		// No old parent revision in metadata, try to find merge base
		if mergeBase, err := e.git.GetMergeBase(ctx, branchName, rebaseBase); err == nil {
			oldParentRev = mergeBase
		}
	}
	if isAnchor {
		oldParentRev, err = e.anchorUpstream(ctx, branchName, rebaseBase, meta, anchorMeta, oldParentRev, reparented && landed(oldParent, rebaseBase))
		if err != nil {
			return RestackBranchResult{Result: RestackConflict}, err
		}
	}

	// Check if branch needs restacking - parent must have changed
	if parentRev == oldParentRev {
		return RestackBranchResult{
			Result:            RestackUnneeded,
			RebasedBranchBase: parentRev,
			Reparented:        reparented,
			OldParent:         oldParent,
			NewParent:         parent,
		}, nil
	}

	result := RestackBranchResult{
		Result: RestackConflict, RebasedBranchBase: parentRev,
		Reparented: reparented, OldParent: oldParent, NewParent: parent,
	}
	oldTip, err := e.branchRev(ctx, snap, branch)
	if err != nil {
		return result, fmt.Errorf("failed to get current branch revision for %s: %w", branchName, err)
	}
	// Pin the replay to the same commit the ref transaction will verify.
	replay, tip, _, err := git.RebaseDetached(ctx, e.git, git.RebaseSpec{Branch: oldTip, Onto: parentRev, OldBase: oldParentRev})
	result.RerereResolvedCount = replay.RerereResolvedCount
	if err != nil {
		return result, fmt.Errorf("rebase failed for %s onto %s (old base %s): %w", branchName, parent, oldParentRev, err)
	}
	if replay.Result == git.RebaseConflict {
		return result, nil
	}
	move := git.BranchRefUpdate{Branch: branchName, ExpectedOld: oldTip, NewRevision: tip}
	if err := e.commitRestack(ctx, snap, move, restackedChildMetadata(meta, parentRev, isAnchor && rebaseBase != e.trunk), reflogRestack, git.RefUpdate{}); err != nil {
		return result, err
	}
	result.Result = RestackDone
	result.NewRev = tip
	return result, nil
}

func (e *engineImpl) applyPreparedStep(ctx context.Context, branch Branch, step preparedStep, snap *restackSnapshot) (RestackBranchResult, error) {
	item := step.item
	if item.Action == RestackPlanApplyMetadataRefresh {
		return e.applyMetadataRefresh(ctx, branch, item, snap)
	}
	result, err := e.applyBranchAndMetadata(ctx, branch, step, snap)
	result.RerereResolvedCount = step.rerereResolved
	return result, err
}

// prepareRestackBlobs hashes the predictable metadata changes together. This
// writes only immutable objects. Worktree holds, revision checks and paired
// ref updates still run in order. A miss or batch failure uses the normal
// single-blob write with the metadata computed at apply time.
func (e *engineImpl) prepareRestackBlobs(ctx context.Context, branches Branches, prepared *PreparedRestack, snap *restackSnapshot) {
	if prepared == nil || len(branches) < 2 {
		return
	}
	values := make([]*git.Meta, 0, len(branches))
	for _, branch := range branches {
		name := branch.Name()
		item := prepared.steps[name].item
		if item.Action != RestackPlanApplyValidated || item.Reparented {
			continue
		}
		meta := snap.meta.Get(name)
		parent := item.ParentRev
		if meta == nil || parent == "" {
			continue
		}
		values = append(values, restackedChildMetadata(meta, parent, item.dependentAnchorParent))
	}
	snap.checkouts.PrepareMetadata(ctx, values)
}

// applyMetadataRefresh corrects a branch's recorded parent revision without
// touching its branch ref or working tree. It runs when planRestackBranch
// finds the branch already sitting exactly on its parent's tip but the
// recorded parentBranchRevision has drifted (never set, or stale from manual
// git operations) — nothing needs to be rebased, only the record fixed, so
// only the metadata ref moves and the result reports RestackUnneeded.
func (e *engineImpl) applyMetadataRefresh(
	ctx context.Context,
	branch Branch,
	item RestackPlanItem,
	snap *restackSnapshot,
) (RestackBranchResult, error) {
	branchName := branch.Name()
	// Metadata records the parent SHA consumed by later planning, so advancing
	// it past a held parent would create the same phantom-parent state as a ref
	// move. A held branch and every descendant must remain completely unchanged.
	if reason := e.holdBranch(ctx, branch, snap, item.ParentRev); reason != "" {
		return RestackBranchResult{Result: RestackUnneeded, RebasedBranchBase: item.ParentRev, HeldBy: reason}, nil
	}
	meta := snap.meta.Get(branchName)
	if meta == nil {
		var err error
		meta, err = e.readMetadata(branchName)
		if err != nil {
			return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: item.ParentRev}, fmt.Errorf("failed to read metadata: %w", err)
		}
	}

	oldMetadataSHA := snap.metaRefSHAs[branchName]
	parentRev := item.ParentRev
	updatedMeta := restackedChildMetadata(meta, parentRev, item.dependentAnchorParent)
	metadataJSON, err := json.Marshal(updatedMeta)
	if err != nil {
		return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: parentRev}, fmt.Errorf("failed to marshal metadata: %w", err)
	}

	metadataSHA, err := git.One(e.git.CreateBlobs(ctx, string(metadataJSON)))
	if err != nil {
		return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: parentRev}, fmt.Errorf("failed to prepare metadata blob: %w", err)
	}

	updates := []git.RefUpdate{
		{RefName: git.MetadataRefName(branchName), NewSHA: metadataSHA, OldSHA: oldMetadataSHA, MustNotExist: oldMetadataSHA == ""},
	}
	if err := e.git.UpdateRefs(ctx, updates, reflogRestack); err != nil {
		e.metadata.InvalidateMetadata(branchName)
		return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: parentRev}, fmt.Errorf("failed to update metadata ref: %w", err)
	}
	e.recordRestackMetadata(branchName, metadataSHA, updatedMeta)

	if snap.meta != nil {
		snap.meta[branchName] = updatedMeta
	}

	return RestackBranchResult{
		Result:            RestackUnneeded,
		RebasedBranchBase: parentRev,
	}, nil
}

func (e *engineImpl) applyBranchAndMetadata(
	ctx context.Context,
	branch Branch,
	step preparedStep,
	snap *restackSnapshot,
) (RestackBranchResult, error) {
	item := step.item
	branchName, newRev, parentRev := item.Branch, item.TargetRev, item.ParentRev

	// See the matching guard in restackBranch: moving the ref without resetting
	// the worktree leaves a staged revert that the next `modify -a` commits, and
	// commitRestack refuses to reset while there is uncommitted work.
	// Hold the branch back instead. This is the plan path, reached by every
	// caller of the restack Executor (modify, squash, absorb, delete, split,
	// reorder, pluck) as well as the `restack` command.
	if reason := e.holdBranch(ctx, branch, snap, newRev); reason != "" {
		return RestackBranchResult{Result: RestackUnneeded, RebasedBranchBase: parentRev, HeldBy: reason}, nil
	}

	meta := snap.meta.Get(branchName)
	if meta == nil {
		var err error
		meta, err = e.readMetadata(branchName)
		if err != nil {
			return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: parentRev}, fmt.Errorf("failed to read metadata: %w", err)
		}
	}

	if item.Reparented {
		meta = meta.WithParentBranchName(&item.NewParent)
		meta = e.withMergedDownstack(meta, item.OldParent, snap.meta)
	}
	updatedMeta := restackedChildMetadata(meta, parentRev, item.dependentAnchorParent)
	if item.Action == RestackPlanApplyAnchor {
		var err error
		updatedMeta, err = e.restackedAnchorMetadata(ctx, branchName, meta, item.NewParent, step.expectedTip, parentRev)
		if err != nil {
			return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: parentRev}, err
		}
	}
	move := git.BranchRefUpdate{Branch: branchName, ExpectedOld: step.expectedTip, NewRevision: newRev}
	if err := e.commitRestack(ctx, snap, move, updatedMeta, reflogRestack, item.anchorGuard); err != nil {
		return RestackBranchResult{Result: RestackConflict, RebasedBranchBase: parentRev}, err
	}

	return RestackBranchResult{
		Result:            RestackDone,
		RebasedBranchBase: parentRev,
		NewRev:            newRev,
		Reparented:        item.Reparented,
		OldParent:         item.OldParent,
		NewParent:         item.NewParent,
	}, nil
}
