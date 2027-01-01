package actions

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	worktreeutil "github.com/getstackit/stackit/internal/worktree"
)

// CleanBranchesDeps are the collaborators branch cleanup needs.
type CleanBranchesDeps struct {
	Engine engine.Engine
	Out    output.Output
	Log    output.Logger
}

// CleanBranchesOptions contains options for cleaning branches
type CleanBranchesOptions struct {
	Force             bool
	InManagedWorktree bool   // True if running from a stackit-managed worktree
	CurrentBranch     string // Name of the current branch (used to skip deletion in worktree)
	RemoteStatuses    engine.BranchRemoteStatuses
}

// CleanBranchesResult contains the result of cleaning branches
type CleanBranchesResult struct {
	DeletedBranches        map[string]string // name -> reason
	BranchesWithNewParents []string
	// Reparented lists the parent changes applied because a parent was deleted,
	// for callers that report how the stack's shape changed.
	Reparented       []ReparentedBranch
	SkippedUnpushed  []string          // branches skipped due to unpushed local changes
	BlockedDeletions []string          // planned deletions blocked by a checkout, including its ancestors
	CheckoutHolds    []RestackHeldInfo // checkouts that directly vetoed a deletion
}

// BranchDeletionPlan contains the planned branch deletions before execution
type BranchDeletionPlan struct {
	// Topology is the read-only view used for filtering and previews.
	// Execution rechecks the repository after interactive confirmation.
	Topology *engine.StackSnapshot
	// BranchesToDelete maps branch name to deletion reason
	BranchesToDelete map[string]string
	// BranchesWithNewParents lists branches that will be reparented
	BranchesWithNewParents []string
	// UtilityBranches tracks which branches in BranchesToDelete are utility branches
	// (e.g., consolidated merge branches). These can be auto-confirmed for deletion
	// when their associated PR is closed/merged.
	UtilityBranches map[string]bool
	// UnpushedBranches tracks which branches in BranchesToDelete have unpushed local changes
	// (local branch is ahead of or diverged from remote)
	UnpushedBranches map[string]bool
	// internal plan for execution
	plan           *deletionPlan
	deleteStatuses engine.DeletionStatuses
	checkoutHolds  []RestackHeldInfo
}

// branchDeletionInfo stores information about a branch marked for deletion
type branchDeletionInfo struct {
	reason     string
	reasonKind engine.DeletionReasonKind
	blockers   map[string]bool
}

// deletionPlan manages the state of branches being deleted
type deletionPlan struct {
	branches map[string]*branchDeletionInfo
}

// ReparentedBranch is one parent change cleanup applied.
type ReparentedBranch struct {
	Branch    string
	OldParent string
	NewParent string
}

type plannedReparentMove struct {
	branchName         string
	oldParentName      string
	newParentName      string
	preserveDivergence bool
	landed             bool
}

func newDeletionPlan() *deletionPlan {
	return &deletionPlan{
		branches: make(map[string]*branchDeletionInfo),
	}
}

func (p *deletionPlan) add(name string, status engine.DeletionStatus, blockers map[string]bool) {
	p.branches[name] = &branchDeletionInfo{
		reason:     status.Reason,
		reasonKind: status.Kind,
		blockers:   blockers,
	}
}

func (p *deletionPlan) removeBlocker(branchName, blockerName string) {
	if info, ok := p.branches[branchName]; ok {
		delete(info.blockers, blockerName)
	}
}

// PlanBranchDeletions identifies branches that should be deleted and builds a deletion plan.
// This does NOT execute any deletions - use ExecuteBranchDeletions to apply the plan.
func PlanBranchDeletions(ctx context.Context, deps CleanBranchesDeps, opts CleanBranchesOptions) (*BranchDeletionPlan, error) {
	topology := deps.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	if opts.CurrentBranch == "" {
		opts.CurrentBranch = topology.CurrentBranch()
	}
	// Phase 1: Identify candidates for deletion
	deleteStatuses, checkoutHolds, utilityBranches, err := identifyBranchesToDelete(ctx, deps, opts)
	if err != nil {
		return nil, err
	}

	// Keep the named source until its dependents restack past the landing.
	for _, name := range topology.BranchNames() {
		if b, ok := topology.Branch(name); ok && b.IsWorktreeAnchor() && b.WorktreeBase != "" {
			delete(deleteStatuses, b.WorktreeBase)
		}
	}

	// Phase 2: Build deletion plan
	plan, branchesWithNewParents, _ := buildDeletionPlan(ctx, deps, topology, deleteStatuses)

	// Build the public plan
	branchesToDelete := make(map[string]string)
	unpushedBranches := make(map[string]bool)
	for name, info := range plan.branches {
		branchesToDelete[name] = info.reason
	}
	for name, status := range deleteStatuses {
		if status.HasUnpushedChanges {
			unpushedBranches[name] = true
		}
	}

	return &BranchDeletionPlan{
		Topology:               topology,
		BranchesToDelete:       branchesToDelete,
		BranchesWithNewParents: branchesWithNewParents,
		checkoutHolds:          checkoutHolds,
		UtilityBranches:        utilityBranches,
		UnpushedBranches:       unpushedBranches,
		plan:                   plan,
		deleteStatuses:         deleteStatuses,
	}, nil
}

// ExecuteBranchDeletions executes a previously planned deletion.
// The branchesToDelete parameter allows filtering which branches from the plan to actually delete.
// If nil, all planned branches are deleted.
func ExecuteBranchDeletions(ctx context.Context, deps CleanBranchesDeps, plannedDeletion *BranchDeletionPlan, branchesToDelete map[string]bool) (*CleanBranchesResult, error) {
	batch, err := resolveDeletions(ctx, deps, plannedDeletion, branchesToDelete, nil)
	if err != nil {
		return nil, err
	}
	apply, err := deps.Engine.PrepareParentUpdatesAfterRemovals(ctx, parentUpdates(batch.moves), batch.branches)
	if err != nil {
		return nil, fmt.Errorf("prepare parent updates: %w", err)
	}
	if err := batch.execute(ctx, deps, apply); err != nil {
		return nil, err
	}
	return &batch.result, nil
}

// PreviewBranchDeletions applies the same checkout vetoes as execution without writing.
func PreviewBranchDeletions(ctx context.Context, deps CleanBranchesDeps, plan *BranchDeletionPlan, selected map[string]bool) (*CleanBranchesResult, error) {
	batch, err := resolveDeletions(ctx, deps, plan, selected, plan.Topology)
	if err != nil {
		return nil, err
	}
	return &batch.result, nil
}

type linkedCheckout struct {
	branch string
	path   engine.WorktreePath
	keepOn string
}

type resolvedDeletion struct {
	result    CleanBranchesResult
	branches  []string
	moves     []plannedReparentMove
	checkouts []linkedCheckout
	retained  []engine.WorktreeInfo
	verify    map[string]string
}

// execute frees only the checkouts approved during selection. If Git refuses
// a removal, no child moves. Recreate freed checkouts on failure even if the
// caller canceled. Never force a checkout over a user's new files.
func (b *resolvedDeletion) execute(ctx context.Context, deps CleanBranchesDeps, apply engine.PreparedParentUpdates) (err error) {
	var freed []linkedCheckout
	defer func() {
		if err == nil {
			return
		}
		for _, wt := range freed {
			if restoreErr := wt.restore(context.WithoutCancel(ctx), deps); restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("restore checkout of %s at %s: %w", wt.branch, wt.path, restoreErr))
			}
		}
	}()
	for _, wt := range b.checkouts {
		if err := wt.remove(ctx, deps); err != nil {
			return err
		}
		freed = append(freed, wt)
	}
	if err := apply(ctx); err != nil {
		return fmt.Errorf("failed to set parent updates: %w", err)
	}
	if err := executeDeletions(ctx, deps, b.branches, b.verify); err != nil {
		return err
	}
	for _, wt := range b.retained {
		deps.Out.Info("Keeping worktree %s with local commits on %s. Run 'stackit create <branch>' in %s to continue this work.",
			wt.DisplayName(), wt.AnchorBranch, wt.Path)
	}
	return nil
}

func resolveDeletions(ctx context.Context, deps CleanBranchesDeps, plannedDeletion *BranchDeletionPlan, branchesToDelete map[string]bool, preview *engine.StackSnapshot) (*resolvedDeletion, error) {
	// Selection consumes its plan. Rebuild from the confirmed candidates so a
	// preview is reusable and execution sees changes made during the prompt.
	filteredStatuses := make(engine.DeletionStatuses)
	for name := range plannedDeletion.plan.branches {
		if branchesToDelete != nil && !branchesToDelete[name] {
			continue
		}
		status := plannedDeletion.deleteStatuses.For(name)
		if !status.SafeToDelete {
			info := plannedDeletion.plan.branches[name]
			status = engine.DeletionStatus{
				SafeToDelete: true,
				Reason:       info.reason,
				Kind:         info.reasonKind,
			}
		}
		filteredStatuses[name] = status
	}

	topology := preview
	if topology == nil {
		topology = deps.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	}
	plan, branchesWithNewParents, reparentMoves := buildDeletionPlan(ctx, deps, topology, filteredStatuses)

	// Selection consumes the plan. A checkout can veto a deletion and block
	// its ancestors, so resolve the whole batch before moving any children.
	candidates := maps.Clone(plan.branches)
	selection, err := prepareDeletions(ctx, deps, plan, topology)
	if err != nil {
		return nil, err
	}
	protectWorktreeAnchors(ctx, deps, topology, selection, preview == nil)
	deleted := selection.branches
	var blocked []string
	deletedBranches := make(map[string]string, len(deleted))
	for _, name := range deleted {
		deletedBranches[name] = candidates[name].reason
		delete(candidates, name)
	}
	if len(candidates) != 0 {
		blocked = slices.Sorted(maps.Keys(candidates))
		selected := make(engine.DeletionStatuses, len(deleted))
		for _, name := range deleted {
			selected[name] = plannedDeletion.deleteStatuses.For(name)
		}
		_, branchesWithNewParents, reparentMoves = buildDeletionPlan(ctx, deps, preview, selected)
	}

	selection.result.DeletedBranches = deletedBranches
	selection.result.BranchesWithNewParents = branchesWithNewParents
	selection.result.Reparented = reparented(reparentMoves)
	selection.result.CheckoutHolds = append(selection.result.CheckoutHolds, plannedDeletion.checkoutHolds...)
	selection.result.BlockedDeletions = blocked
	selection.moves = reparentMoves
	return selection, nil
}

// identifyBranchesToDelete pre-calculates deletion status for all tracked branches.
// Returns the branches to delete, branches held by the current checkout,
// and which branches are utility branches (e.g., consolidated merge branches).
func identifyBranchesToDelete(ctx context.Context, deps CleanBranchesDeps, opts CleanBranchesOptions) (engine.DeletionStatuses, []RestackHeldInfo, map[string]bool, error) {
	eng := deps.Engine
	c := ctx

	deps.Log.Info("identifyBranchesToDelete started force=%v inManagedWorktree=%v", opts.Force, opts.InManagedWorktree)
	identifyStart := time.Now()

	// Collect non-trunk candidate branch names
	allTrackedBranches := eng.AllBranches()
	candidateNames := allTrackedBranches.WithoutTrunk().Names()

	// Single batch call to engine for deletion statuses
	batchStart := time.Now()
	statuses, err := eng.GetDeletionStatuses(c, candidateNames)
	deps.Log.Info("GetDeletionStatuses completed durationMs=%d candidateCount=%d ok=%v",
		time.Since(batchStart).Milliseconds(), len(candidateNames), err == nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to get deletion statuses: %w", err)
	}

	deleteStatuses := make(engine.DeletionStatuses) // name -> status
	utilityBranches := make(map[string]bool)        // branches that are utility type
	var holds []RestackHeldInfo
	root := eng.RepoRoot()
	inLinkedWorktree := opts.InManagedWorktree || git.GetGitDir(root) != git.GetGitCommonDir(root)
	remoteStatuses := opts.RemoteStatuses
	if remoteStatuses == nil {
		branchesNeedingRemoteStatus := engine.NewBranchesBuilder(len(candidateNames))
		for _, name := range candidateNames {
			if statuses.For(name).SafeToDelete {
				branchesNeedingRemoteStatus.Add(eng.GetBranch(name))
			}
		}
		remoteCtx, cancelRemote := git.WithRemoteOperationTimeout(ctx)
		remoteStatuses = eng.ReadBranchRemoteStatuses(remoteCtx, branchesNeedingRemoteStatus.Build())
		cancelRemote()
	}

	for _, name := range candidateNames {
		status := statuses.For(name)
		if !status.SafeToDelete {
			continue
		}

		// A linked checkout cannot remove itself to free its branch.
		if inLinkedWorktree && name == opts.CurrentBranch {
			holds = append(holds, CurrentWorktreeCleanupHold(name, engine.WorktreePath(root)))
			deps.Log.Info("identifyBranchesToDelete skipped (worktree) branch=%v", name)
			continue
		}

		// Check if local branch has unpushed changes relative to remote
		branch := eng.GetBranch(name)
		remoteStatus := remoteStatuses[name]
		// A missing remote branch cannot prove that the local tip was pushed.
		// This is common after a closed PR's remote branch is deleted; treating
		// it as clean would make non-interactive sync discard local follow-up
		// commits without a prompt. Preserve the branch until an explicit user
		// action decides otherwise.
		diverged := remoteStatus.Diverged()
		if diverged && status.Kind == engine.DeletionReasonMergedPR && eng.IsLandedReplay(ctx, branch, remoteStatus) {
			diverged = false
		}
		if remoteStatus.Ahead() || diverged ||
			(status.Kind == engine.DeletionReasonClosedPR && remoteStatus.MissingRemote()) {
			status.HasUnpushedChanges = true
			deps.Log.Info("identifyBranchesToDelete branch has unpushed or unverifiable changes branch=%v ahead=%v diverged=%v missingRemote=%v", name, remoteStatus.Ahead(), remoteStatus.Diverged(), remoteStatus.MissingRemote())
		}

		deleteStatuses[name] = status

		// Track utility branches using in-memory branch state (no extra fetch)
		if eng.GetBranchType(branch) == git.BranchTypeUtility {
			utilityBranches[name] = true
		}

		deps.Log.Info("identifyBranchesToDelete marked for deletion branch=%v reason=%v unpushed=%v", name, status.Reason, status.HasUnpushedChanges)
	}

	deps.Log.Info("identifyBranchesToDelete completed durationMs=%d toDeleteCount=%v skippedCount=%v",
		time.Since(identifyStart).Milliseconds(), len(deleteStatuses), len(holds))

	return deleteStatuses, holds, utilityBranches, nil
}

// buildDeletionPlan constructs the deletion hierarchy and records parent updates
// for surviving branches. It does not mutate branch metadata.
func buildDeletionPlan(ctx context.Context, deps CleanBranchesDeps, topology *engine.StackSnapshot, deleteStatuses engine.DeletionStatuses) (*deletionPlan, []string, []plannedReparentMove) {
	eng := deps.Engine
	out := deps.Out

	plan := newDeletionPlan()
	branchesWithNewParents := []string{}
	reparentMoves := []plannedReparentMove{}
	visited := make(map[string]bool)

	// A preview has one immutable view. Execution can follow a prompt or
	// worktree removal, so resolve the actual topology on each replan.
	if topology == nil {
		topology = eng.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	}
	branchesToProcess := topology.Children(topology.TrunkName())
	// DFS visits parents first. Carry the nearest surviving parent past
	// deleted nodes once, even when many children share the same path.
	replacements := make(map[string]string, len(deleteStatuses))
	landedReplacements := make(map[string]bool, len(deleteStatuses))

	// Adopt branches stranded by ghost ancestors. If the user manually ran
	// `git branch -D` on a parent, its metadata is still on disk but the git
	// ref is gone — the graph treats children of that ghost as roots, so the
	// trunk-children DFS above misses them entirely. Synthesize deletion
	// entries for each ghost so the existing reparent + cleanup machinery
	// runs against them.
	branchesToProcess = appendStrandedRoots(ctx, eng, topology, deleteStatuses, branchesToProcess)

	for len(branchesToProcess) > 0 {
		branchName := branchesToProcess[len(branchesToProcess)-1]
		branchesToProcess = branchesToProcess[:len(branchesToProcess)-1]

		if visited[branchName] {
			continue
		}
		visited[branchName] = true

		status, shouldDelete := deleteStatuses[branchName]
		branch, _ := topology.Branch(branchName)
		children := topology.Children(branchName)
		branchesToProcess = append(branchesToProcess, children...)

		parent := branch.Parent
		survivor, replacing := replacements[parent]
		if !replacing {
			survivor = parent
		}
		if shouldDelete {
			replacements[branchName] = survivor
			landed := status.Kind == engine.DeletionReasonMergedPR || status.Kind == engine.DeletionReasonMergedIntoTrunk
			landedReplacements[branchName] = landed && (!replacing || landedReplacements[parent])
			blockers := children.Set()
			plan.add(branchName, status, blockers)
			out.Debug("Marked %s for deletion. Reason: %s. Blockers: %v", branchName, status.Reason, blockers)
		} else if replacing {
			out.Debug("Planned parent update for %s from %s to %s.", branchName, parent, survivor)
			plan.removeBlocker(parent, branchName)
			branchesWithNewParents = append(branchesWithNewParents, branchName)
			reparentMoves = append(reparentMoves, plannedReparentMove{
				branchName: branchName, oldParentName: parent, newParentName: survivor,
				preserveDivergence: shouldPreserveDivergenceOnReparent(plan, parent),
				landed:             landedReplacements[parent],
			})
		}
	}

	// Handle "orphan" branches (untracked branches identified for deletion)
	for branchName, status := range deleteStatuses {
		if !visited[branchName] {
			// This branch is disconnected from the trunk hierarchy but should still be deleted
			plan.add(branchName, status, make(map[string]bool))
			visited[branchName] = true
			out.Debug("Marked orphan branch %s for deletion. Reason: %s", branchName, status.Reason)
		}
	}

	return plan, branchesWithNewParents, reparentMoves
}

// errMainWorktreeCheckout marks a branch that cannot be deleted because it is
// checked out in the main working tree, which — unlike a linked worktree —
// cannot be removed to free the branch.
var errMainWorktreeCheckout = errors.New("checked out in the main working tree")

var errCurrentWorktreeCheckout = errors.New("checked out in the worktree running sync")

// CurrentWorktreeCleanupHold reports how to clean up a linked checkout or a
// branch in that checkout without removing the directory running sync.
func CurrentWorktreeCleanupHold(branch string, path engine.WorktreePath) RestackHeldInfo {
	return RestackHeldInfo{
		Branch: branch, Reason: fmt.Sprintf("current worktree at %s", path),
		CleanupFromMain: true,
	}
}

// prepareDeletions selects a children-first batch without modifying Git.
func prepareDeletions(ctx context.Context, deps CleanBranchesDeps, plan *deletionPlan, preview *engine.StackSnapshot) (*resolvedDeletion, error) {
	selection := &resolvedDeletion{}
	if len(plan.branches) == 0 {
		return selection, nil
	}

	eng := deps.Engine
	out := deps.Out
	c := ctx

	// Inspect one snapshot for selection. Recheck linked checkouts immediately
	// before removal in case a checkout changed during preparation.
	listStart := time.Now()
	worktrees, err := eng.ListWorktrees(c)
	deps.Log.Info("list worktrees for cleanup completed durationMs=%d worktreeCount=%d",
		time.Since(listStart).Milliseconds(), len(worktrees))
	if err != nil {
		return nil, fmt.Errorf("list worktrees for branch cleanup: %w", err)
	}

	selectionStart := time.Now()
	worktreesFailed := 0
	var checkoutHolds []RestackHeldInfo
	branchNames := selectBranchesForDeletion(plan, func(name string) bool {
		path, inspectErr := inspectDeletionCheckout(c, name, worktrees, eng, out)
		switch {
		case errors.Is(inspectErr, errMainWorktreeCheckout):
			// Drop just this branch. Keeping it would fail the atomic ref
			// batch and take every other branch's cleanup down with it.
			checkoutHolds = append(checkoutHolds, RestackHeldInfo{Branch: name, Reason: "checked out in the main worktree"})
			out.Warn("Cannot delete %s. Switch branches in the main worktree, then sync again.", output.BranchName(name))
			return false
		case errors.Is(inspectErr, errCurrentWorktreeCheckout):
			checkoutHolds = append(checkoutHolds, CurrentWorktreeCleanupHold(name, path))
			return false
		case inspectErr != nil:
			hold := RestackHeldInfo{Branch: name, Reason: inspectErr.Error()}
			if errors.Is(inspectErr, worktreeutil.ErrIgnoredFiles) {
				hold.IgnoredFiles = true
				// An unmanaged checkout has no Stackit selector. Never guess from the path.
				managed, _ := eng.ListManagedWorktrees(c)
				for _, wt := range managed {
					if wt.Path == path {
						hold.DetachWorktree = wt.DisplayName()
						break
					}
				}
			}
			checkoutHolds = append(checkoutHolds, hold)
			out.Warn("Could not remove worktree for branch %s: %v", name, inspectErr)
			worktreesFailed++
			return false
		}
		if path != "" {
			selection.checkouts = append(selection.checkouts, linkedCheckout{branch: name, path: path})
		}
		return true
	}, func(name string) string {
		if preview != nil {
			if branch, ok := preview.Branch(name); ok {
				return branch.Parent
			}
		}
		return eng.GetBranch(name).ParentOrTrunk()
	})
	deps.Log.Info("select branches for cleanup completed durationMs=%d branchCount=%d linkedCheckouts=%d worktreesFailed=%d checkoutHolds=%d",
		time.Since(selectionStart).Milliseconds(), len(branchNames), len(selection.checkouts), worktreesFailed, len(checkoutHolds))

	selection.result.CheckoutHolds = checkoutHolds
	selection.branches = branchNames
	return selection, nil
}

// executeDeletions deletes the selected branches in one engine batch.
func executeDeletions(ctx context.Context, deps CleanBranchesDeps, branchNames []string, verify map[string]string) error {
	if len(branchNames) == 0 {
		return nil
	}

	eng := deps.Engine
	out := deps.Out
	branches := engine.NewBranchesBuilder(len(branchNames))
	for _, name := range branchNames {
		branches.Add(eng.GetBranch(name))
	}

	engineStart := time.Now()
	var engineErr error
	if len(verify) == 0 {
		_, engineErr = eng.DeleteBranches(ctx, branches.Build())
	} else {
		_, engineErr = eng.DeleteBranchesWithChecks(ctx, branches.Build(), verify)
	}
	deps.Log.Info("engine delete branches completed durationMs=%d branchCount=%d ok=%v",
		time.Since(engineStart).Milliseconds(), len(branchNames), engineErr == nil)
	if engineErr != nil {
		return fmt.Errorf("failed to delete branches [%s]: %w", strings.Join(branchNames, ", "), engineErr)
	}

	pushStart := time.Now()
	err := eng.DeleteRemoteMetadataForBranches(ctx, branchNames)
	deps.Log.Info("delete remote metadata refs completed durationMs=%d branchCount=%d ok=%v",
		time.Since(pushStart).Milliseconds(), len(branchNames), err == nil)
	if err != nil {
		out.Debug("Failed to batch delete remote metadata: %v", err)
	}

	for _, name := range branchNames {
		out.Info("Deleted branch %s", output.BranchName(name))
	}

	return nil
}

// selectBranchesForDeletion resolves the deletion plan without mutating Git.
// A branch rejected by canDelete is removed from the plan but remains a blocker
// for its parent, preventing an unsafe ancestor deletion. Selected branches are
// returned in children-before-parent order for DeleteBranches.
func selectBranchesForDeletion(plan *deletionPlan, canDelete func(string) bool, parentName func(string) string) []string {
	var selected []string
	for {
		var candidates []string
		for name, info := range plan.branches {
			if len(info.blockers) == 0 {
				candidates = append(candidates, name)
			}
		}
		if len(candidates) == 0 {
			return selected
		}
		slices.Sort(candidates)

		selectedInLayer := make([]string, 0, len(candidates))
		for _, name := range candidates {
			if canDelete(name) {
				selectedInLayer = append(selectedInLayer, name)
				continue
			}
			delete(plan.branches, name)
		}
		if len(selectedInLayer) == 0 {
			return selected
		}

		for _, name := range selectedInLayer {
			delete(plan.branches, name)
			plan.removeBlocker(parentName(name), name)
		}
		selected = append(selected, selectedInLayer...)
	}
}

// appendStrandedRoots adds branches whose metadata-parent no longer exists
// as a git ref to the DFS queue, and synthesizes deletion entries for every
// ghost ancestor along the way. Returns the updated queue.
//
// "Ghost" = present in metadata refs (refs/stackit/metadata/<name>) but no
// corresponding refs/heads/<name>. The most common cause is the user
// running `git branch -D <merged-branch>` directly instead of letting
// stackit clean up.
func appendStrandedRoots(ctx context.Context, eng engine.Engine, topology *engine.StackSnapshot, deleteStatuses engine.DeletionStatuses, queue []string) []string {
	trunkName := topology.TrunkName()
	for _, rootName := range topology.RootBranches() {
		root, _ := topology.Branch(rootName)
		if rootName == trunkName || root.Parent == "" {
			continue
		}

		// Missing parents have no snapshot node. Inspect only this ghost
		// chain live to recover metadata for branches whose refs are gone.
		ghostName := root.Parent
		for ghostName != "" && ghostName != trunkName {
			if _, exists := topology.Branch(ghostName); exists {
				break
			}
			if _, already := deleteStatuses[ghostName]; already {
				break
			}
			kind := engine.DeletionReasonGhost
			reason := "branch no longer exists locally"
			if meta, err := eng.ReadMetadataRaw(ctx, ghostName); err == nil && meta != nil {
				if pr := meta.GetPrInfo(); pr != nil && pr.State != nil && *pr.State == git.PRStateMerged {
					kind = engine.DeletionReasonMergedPR
					reason = "branch deleted locally; PR was merged"
				}
			}
			deleteStatuses[ghostName] = engine.DeletionStatus{
				SafeToDelete: true,
				Reason:       reason,
				Kind:         kind,
			}
			ghostBranch := eng.GetBranch(ghostName)
			ghostParent := ghostBranch.Parent()
			if ghostParent == nil {
				break
			}
			ghostName = ghostParent.Name()
		}

		queue = append(queue, rootName)
	}
	return queue
}

// Preserve divergence when old parent is being removed as merged/empty.
// This avoids replaying parent commits after squash merge cleanup.
func shouldPreserveDivergenceOnReparent(plan *deletionPlan, oldParentName string) bool {
	info, ok := plan.branches[oldParentName]
	if !ok || info == nil {
		return false
	}

	switch info.reasonKind {
	case engine.DeletionReasonMergedPR, engine.DeletionReasonMergedIntoTrunk, engine.DeletionReasonEmptyWithPR:
		return true
	default:
		return false
	}
}

func parentUpdates(moves []plannedReparentMove) []engine.BranchParentUpdate {
	updates := make([]engine.BranchParentUpdate, len(moves))
	for i, move := range moves {
		mode := engine.DivergenceRecompute
		if move.preserveDivergence {
			mode = engine.DivergencePreserve
		}
		updates[i] = engine.BranchParentUpdate{
			Branch:    move.branchName,
			NewParent: move.newParentName,
			Mode:      mode,
			Landed:    move.landed,
		}
	}
	return updates
}

func reparented(moves []plannedReparentMove) []ReparentedBranch {
	result := make([]ReparentedBranch, len(moves))
	for i, move := range moves {
		result[i] = ReparentedBranch{Branch: move.branchName, OldParent: move.oldParentName, NewParent: move.newParentName}
	}
	return result
}

// deletionCheckout returns the linked checkout which would need to be removed.
func deletionCheckout(branchName string, worktrees git.WorktreeList, eng engine.Engine, out output.Output) (engine.WorktreePath, error) {
	worktreePath := worktrees.PathForBranch(branchName)
	if worktreePath == "" {
		return "", nil // Branch not in any worktree
	}

	for _, wt := range worktrees {
		if wt.Branch != branchName {
			continue
		}
		if wt.Path != worktreePath {
			return "", fmt.Errorf("branch %s is checked out in multiple worktrees", branchName)
		}
		if wt.Locked {
			return "", fmt.Errorf("worktree %s is locked", wt.Path)
		}
		if wt.Prunable {
			return "", fmt.Errorf("worktree %s %s", wt.Path, git.PrunableWorktreeReason)
		}
	}

	// The main working tree can never be removed to free its branch.
	if worktrees.IsMain(worktreePath) {
		// Unless it is where we are running: DeleteBranches checks out trunk
		// when the batch contains its own HEAD, which frees the branch.
		if git.IsMainWorktree(worktreePath, eng.RepoRoot()) {
			out.Debug("Branch %s is checked out here; deletion will switch to trunk first", branchName)
			return "", nil
		}
		// Someone else's checkout. Report it rather than claiming the branch is
		// ready to delete: refs are deleted in one atomic batch, so git rejects
		// the whole batch over this one branch and nothing gets cleaned.
		out.Debug("Branch %s is checked out in the main worktree at %s, not removing", branchName, worktreePath)
		return "", errMainWorktreeCheckout
	}

	// Recheck the physical checkout during selection and just before
	// removal. A branch may have moved into the current checkout since
	// sync identified its deletion candidates.
	if git.SameWorktreePath(worktreePath, engine.WorktreePath(eng.RepoRoot())) {
		return worktreePath, errCurrentWorktreeCheckout
	}
	return worktreePath, nil
}

func inspectDeletionCheckout(ctx context.Context, name string, worktrees git.WorktreeList, eng engine.Engine, out output.Output) (engine.WorktreePath, error) {
	path, err := deletionCheckout(name, worktrees, eng, out)
	if err != nil || path == "" {
		return path, err
	}
	dirty, err := eng.WorktreeHasUncommittedChanges(ctx, path)
	if err != nil {
		return "", err
	}
	if dirty {
		return "", fmt.Errorf("worktree %s has uncommitted changes", path)
	}
	return path, worktreeutil.CheckAutomaticRemoval(ctx, eng, path)
}

func (wt linkedCheckout) remove(ctx context.Context, deps CleanBranchesDeps) error {
	current, err := deps.Engine.ListWorktrees(ctx)
	if err != nil {
		return err
	}
	path, err := inspectDeletionCheckout(ctx, wt.branch, current, deps.Engine, deps.Out)
	if err != nil {
		return err
	}
	if path != wt.path {
		return fmt.Errorf("checkout of %s changed during cleanup", wt.branch)
	}
	if wt.keepOn != "" {
		return worktreeutil.ReattachAutomaticCheckout(ctx, path, wt.branch, wt.keepOn)
	}
	if err := worktreeutil.RemoveAutomaticCheckout(ctx, deps.Engine, path, wt.branch, ""); err != nil {
		return fmt.Errorf("remove worktree at %s for branch %s: %w", path, wt.branch, err)
	}
	deps.Out.Info("Removed worktree at %s for branch %s", path, wt.branch)
	return nil
}

func (wt linkedCheckout) restore(ctx context.Context, deps CleanBranchesDeps) error {
	if wt.keepOn != "" {
		return worktreeutil.ReattachAutomaticCheckout(ctx, wt.path, wt.keepOn, wt.branch)
	}
	return deps.Engine.AddWorktree(ctx, wt.path, wt.branch, git.WorktreeAttached)
}
