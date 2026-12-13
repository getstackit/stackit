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
	Reparented        []ReparentedBranch
	SkippedInWorktree []string          // branches that couldn't be deleted from worktree
	SkippedUnpushed   []string          // branches skipped due to unpushed local changes
	BlockedDeletions  []string          // planned deletions blocked by a checkout, including its ancestors
	CheckoutHolds     []RestackHeldInfo // checkouts that directly vetoed a deletion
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
	// SkippedInWorktree lists branches skipped due to being in a worktree
	SkippedInWorktree []string
	// UtilityBranches tracks which branches in BranchesToDelete are utility branches
	// (e.g., consolidated merge branches). These can be auto-confirmed for deletion
	// when their associated PR is closed/merged.
	UtilityBranches map[string]bool
	// UnpushedBranches tracks which branches in BranchesToDelete have unpushed local changes
	// (local branch is ahead of or diverged from remote)
	UnpushedBranches map[string]bool
	// internal plan for execution
	plan           *deletionPlan
	reparentMoves  []plannedReparentMove
	deleteStatuses engine.DeletionStatuses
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
	deleteStatuses, skippedInWorktree, utilityBranches, err := identifyBranchesToDelete(ctx, deps, opts)
	if err != nil {
		return nil, err
	}

	// Phase 2: Build deletion plan
	plan, branchesWithNewParents, reparentMoves := buildDeletionPlan(ctx, deps, topology, deleteStatuses)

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
		SkippedInWorktree:      skippedInWorktree,
		UtilityBranches:        utilityBranches,
		UnpushedBranches:       unpushedBranches,
		plan:                   plan,
		reparentMoves:          reparentMoves,
		deleteStatuses:         deleteStatuses,
	}, nil
}

// ExecuteBranchDeletions executes a previously planned deletion.
// The branchesToDelete parameter allows filtering which branches from the plan to actually delete.
// If nil, all planned branches are deleted.
func ExecuteBranchDeletions(ctx context.Context, deps CleanBranchesDeps, plannedDeletion *BranchDeletionPlan, branchesToDelete map[string]bool) (*CleanBranchesResult, error) {
	result, deleted, moves := resolveDeletions(ctx, deps, plannedDeletion, branchesToDelete, nil, removeWorktreeIfCheckedOut)
	if err := applyReparentMoves(ctx, deps, moves, deleted); err != nil {
		return nil, err
	}
	if err := executeDeletions(ctx, deps, deleted); err != nil {
		return nil, err
	}
	return result, nil
}

// PreviewBranchDeletions consumes the plan using read-only checkout checks.
// A veto holds its ancestors just as it does when freeing real checkouts.
func PreviewBranchDeletions(ctx context.Context, deps CleanBranchesDeps, plan *BranchDeletionPlan, selected map[string]bool) *CleanBranchesResult {
	result, _, _ := resolveDeletions(ctx, deps, plan, selected, plan.Topology, inspectDeletionCheckout)
	return result
}

type checkDeletionCheckout func(context.Context, string, git.WorktreeList, engine.Engine, output.Output) (engine.WorktreePath, error)

func resolveDeletions(ctx context.Context, deps CleanBranchesDeps, plannedDeletion *BranchDeletionPlan, branchesToDelete map[string]bool, preview *engine.StackSnapshot, check checkDeletionCheckout) (*CleanBranchesResult, []string, []plannedReparentMove) {
	plan := plannedDeletion.plan
	branchesWithNewParents := plannedDeletion.BranchesWithNewParents
	reparentMoves := plannedDeletion.reparentMoves

	// Filter the user's selection against the captured candidates. Execution
	// replans even when all candidates were accepted, since branch parents
	// may have changed while the prompt was open.
	if branchesToDelete != nil || preview == nil {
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

		plan, branchesWithNewParents, reparentMoves = buildDeletionPlan(ctx, deps, preview, filteredStatuses)
	}

	// Selection consumes the plan. A checkout can veto a deletion and block
	// its ancestors, so resolve the whole batch before moving any children.
	candidates := maps.Clone(plan.branches)
	deleted, checkoutHolds := prepareDeletions(ctx, deps, plan, preview, check)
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

	return &CleanBranchesResult{
		DeletedBranches:        deletedBranches,
		BranchesWithNewParents: branchesWithNewParents,
		Reparented:             reparented(reparentMoves),
		SkippedInWorktree:      plannedDeletion.SkippedInWorktree,
		CheckoutHolds:          checkoutHolds,
		BlockedDeletions:       blocked,
	}, deleted, reparentMoves
}

// identifyBranchesToDelete pre-calculates deletion status for all tracked branches.
// Returns the branches to delete, any branches that were skipped due to being in a worktree,
// and which branches are utility branches (e.g., consolidated merge branches).
func identifyBranchesToDelete(ctx context.Context, deps CleanBranchesDeps, opts CleanBranchesOptions) (engine.DeletionStatuses, []string, map[string]bool, error) {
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
	var skippedInWorktree []string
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

		// Skip current branch if in a managed worktree (can't checkout trunk to delete it)
		if opts.InManagedWorktree && name == opts.CurrentBranch {
			skippedInWorktree = append(skippedInWorktree, name)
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
		if remoteStatus.Ahead() || remoteStatus.Diverged() ||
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
		time.Since(identifyStart).Milliseconds(), len(deleteStatuses), len(skippedInWorktree))

	return deleteStatuses, skippedInWorktree, utilityBranches, nil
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

// prepareDeletions frees linked worktrees and selects a children-first batch.
// The second result names the checkouts that blocked deletion.
func prepareDeletions(ctx context.Context, deps CleanBranchesDeps, plan *deletionPlan, preview *engine.StackSnapshot, check checkDeletionCheckout) ([]string, []RestackHeldInfo) {
	if len(plan.branches) == 0 {
		return nil, nil
	}

	eng := deps.Engine
	out := deps.Out
	c := ctx

	// Snapshot the worktree list once for the whole cleanup. Deleting a
	// worktree cannot make another branch appear in a worktree, so this list is
	// sufficient for every branch selected below.
	listStart := time.Now()
	worktrees, err := eng.ListWorktrees(c)
	deps.Log.Info("list worktrees for cleanup completed durationMs=%d worktreeCount=%d",
		time.Since(listStart).Milliseconds(), len(worktrees))
	if err != nil {
		out.Debug("Failed to list worktrees for branch cleanup: %v", err)
		worktrees = git.WorktreeList{}
	}

	selectionStart := time.Now()
	worktreesRemoved := 0
	worktreesFailed := 0
	var checkoutHolds []RestackHeldInfo
	branchNames := selectBranchesForDeletion(plan, func(name string) bool {
		removed, removeErr := check(c, name, worktrees, eng, out)
		switch {
		case errors.Is(removeErr, errMainWorktreeCheckout):
			// Drop just this branch. Keeping it would fail the atomic ref
			// batch and take every other branch's cleanup down with it.
			checkoutHolds = append(checkoutHolds, RestackHeldInfo{Branch: name, Reason: "checked out in the main worktree"})
			out.Warn("Cannot delete %s. Switch branches in the main worktree, then sync again.", output.BranchName(name))
			return false
		case removeErr != nil:
			checkoutHolds = append(checkoutHolds, RestackHeldInfo{Branch: name, Reason: removeErr.Error()})
			out.Warn("Could not remove worktree for branch %s: %v", name, removeErr)
			worktreesFailed++
			return false
		}
		if removed != "" {
			worktreesRemoved++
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
	deps.Log.Info("select branches for cleanup completed durationMs=%d branchCount=%d worktreesRemoved=%d worktreesFailed=%d checkoutHolds=%d",
		time.Since(selectionStart).Milliseconds(), len(branchNames), worktreesRemoved, worktreesFailed, len(checkoutHolds))

	return branchNames, checkoutHolds
}

// executeDeletions deletes the selected branches in one engine batch.
func executeDeletions(ctx context.Context, deps CleanBranchesDeps, branchNames []string) error {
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
	_, engineErr := eng.DeleteBranches(ctx, branches.Build())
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

func applyReparentMoves(ctx context.Context, deps CleanBranchesDeps, moves []plannedReparentMove, removed []string) error {
	if len(moves) == 0 {
		return nil
	}

	eng := deps.Engine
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
		}
	}
	if err := eng.ApplyParentUpdatesAfterRemovals(ctx, updates, removed); err != nil {
		return fmt.Errorf("failed to set parent updates: %w", err)
	}
	return nil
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
		if wt.Branch == branchName && wt.Prunable {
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

	return worktreePath, nil
}

func inspectDeletionCheckout(ctx context.Context, name string, worktrees git.WorktreeList, eng engine.Engine, out output.Output) (engine.WorktreePath, error) {
	path, err := deletionCheckout(name, worktrees, eng, out)
	if err != nil || path == "" {
		return "", err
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

func removeWorktreeIfCheckedOut(ctx context.Context, branchName string, worktrees git.WorktreeList, eng engine.Engine, out output.Output) (engine.WorktreePath, error) {
	worktreePath, err := inspectDeletionCheckout(ctx, branchName, worktrees, eng, out)
	if err != nil || worktreePath == "" {
		return "", err
	}
	out.Debug("Removing worktree at %s for branch %s", worktreePath, branchName)

	if err := eng.RemoveWorktree(ctx, worktreePath); err != nil {
		return worktreePath, fmt.Errorf("failed to remove worktree at %s for branch %s: %w", worktreePath, branchName, err)
	}

	out.Info("Removed worktree at %s for branch %s", worktreePath, branchName)
	return worktreePath, nil
}
