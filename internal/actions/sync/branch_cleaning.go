package sync

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
)

// cleanBranches handles cleaning merged/closed branches
func cleanBranches(ctx context.Context, deps Deps, opts *Options, dirtyAnchors dirtyAnchorSet, remoteStatuses engine.BranchRemoteStatuses, handler Handler, summary *Summary) (*actions.CleanBranchesResult, error) {
	// Only emit phase start if we have branches that might need cleaning
	allBranches := deps.Engine.AllBranches()
	hasBranchesToCheck := slices.ContainsFunc(allBranches, func(b engine.Branch) bool { return !b.IsTrunk() })

	if hasBranchesToCheck {
		handler.EmitEvent(Event{Phase: PhaseClean, Type: EventStarted})
	}

	cleanStart := time.Now()
	plan, err := planCleanup(ctx, deps, opts, dirtyAnchors, remoteStatuses)
	if err != nil {
		return nil, err
	}
	// Log each branch and its deletion reason
	if len(plan.BranchesToDelete) > 0 {
		// Sort branch names for consistent logging
		names := slices.Sorted(maps.Keys(plan.BranchesToDelete))

		// Build detailed log message
		var logDetails []string
		for _, name := range names {
			reason := plan.BranchesToDelete[name]
			logDetails = append(logDetails, name+": "+reason)
		}
		deps.Log.Info("branches planned for deletion count=%d branches=[%s]",
			len(plan.BranchesToDelete), strings.Join(logDetails, ", "))
	}

	// Phase 2: Build final deletion set.
	// Always pass an explicit filter to ExecuteBranchDeletions so any upstream
	// filtering (e.g. dirty stack exclusions) is enforced in both interactive
	// and non-interactive flows.
	branchesToDelete := automaticDeletions(plan)
	if handler.IsInteractive() && len(plan.BranchesToDelete) > 0 {
		// Auto-confirm utility branches (e.g., consolidated merge branches)
		// These don't need user confirmation since their PRs are already closed/merged
		branchesToDelete = make(map[string]bool)
		branchesToPrompt := make(map[string]string)

		for name, reason := range plan.BranchesToDelete {
			if plan.UtilityBranches[name] && !plan.UnpushedBranches[name] {
				// Utility branch with no unpushed local changes - auto-confirm without prompting.
				branchesToDelete[name] = true
				deps.Out.Info("Auto-deleting utility branch %s (%s)",
					output.BranchName(name), reason)
			} else {
				// Regular branch - add to prompt list
				branchesToPrompt[name] = reason
			}
		}

		// Prompt user for non-utility branches only
		if len(branchesToPrompt) > 0 {
			confirmed, err := handler.PromptBranchDeletions(branchesToPrompt, plan.UnpushedBranches)
			if err != nil {
				return nil, err
			}
			maps.Copy(branchesToDelete, confirmed)
		}
	}

	// Phase 3: Execute deletions
	result, err := actions.ExecuteBranchDeletions(ctx, deps.Cleanup, plan, branchesToDelete)
	if err != nil {
		return nil, err
	}

	// Collect branches that were skipped due to unpushed changes
	for name := range plan.UnpushedBranches {
		if _, wasDeleted := result.DeletedBranches[name]; !wasDeleted {
			result.SkippedUnpushed = append(result.SkippedUnpushed, name)
		}
	}
	slices.Sort(result.SkippedUnpushed)

	deps.Log.Info("clean branches completed durationMs=%d deletedCount=%d", time.Since(cleanStart).Milliseconds(), len(result.DeletedBranches))

	// Emit events for each deleted branch
	for name, reason := range result.DeletedBranches {
		handler.EmitEvent(Event{
			Phase:   PhaseClean,
			Type:    EventCompleted,
			Branch:  name,
			Message: reason,
		})
		summary.BranchesDeleted++
	}

	// Reparenting past a deleted parent changes the shape of the user's stack,
	// so it is reported alongside the deletions rather than left implicit.
	for _, move := range result.Reparented {
		handler.EmitEvent(Event{
			Phase:      PhaseClean,
			Type:       EventCompleted,
			Branch:     move.Branch,
			Reparented: true,
			OldParent:  move.OldParent,
			NewParent:  move.NewParent,
		})
		summary.BranchesReparented++
	}

	// Warn about branches that couldn't be deleted from worktree
	for _, name := range result.SkippedInWorktree {
		deps.Out.Warn("Cannot delete %s from worktree. Run sync from the main repository to clean up.",
			output.CurrentBranch(name))
	}

	// Branches checked out in the main working tree cannot be freed by removing
	// a worktree, so switching branches is the only way to clean them up.
	for _, name := range result.SkippedCheckedOut {
		summary.recordHold(name, "checked out in the main worktree")
		deps.Out.Warn("Cannot delete %s. Switch branches in the main worktree, then sync again.",
			output.BranchName(name))
	}

	// Warn about branches skipped due to unpushed changes
	for _, name := range result.SkippedUnpushed {
		deps.Out.Warn("Skipped %s — has unpushed local changes. Push first or delete manually with 'git branch -D %s'.",
			output.BranchName(name), name)
	}

	return result, nil
}

func planCleanup(ctx context.Context, deps Deps, opts *Options, dirtyAnchors dirtyAnchorSet, remoteStatuses engine.BranchRemoteStatuses) (*actions.BranchDeletionPlan, error) {
	// Get current branch name for worktree detection
	currentBranchName := ""
	if currentBranch := deps.Engine.CurrentBranch(ctx); currentBranch != nil {
		currentBranchName = currentBranch.Name()
	}

	// Phase 1: Plan which branches to delete
	plan, err := actions.PlanBranchDeletions(ctx, deps.Cleanup, actions.CleanBranchesOptions{
		Force:             opts.Force,
		InManagedWorktree: deps.Here.InManagedWorktree,
		CurrentBranch:     currentBranchName,
		RemoteStatuses:    remoteStatuses,
	})
	if err != nil {
		return nil, err
	}

	// Filter out branches in dirty stacks - don't delete them while worktree has uncommitted changes
	for name := range plan.BranchesToDelete {
		if dirtyAnchors.includes(deps.Engine, name) {
			delete(plan.BranchesToDelete, name)
		}
	}

	return plan, nil
}

// A preview assumes no interactive approval to discard unpushed work.
func automaticDeletions(plan *actions.BranchDeletionPlan) map[string]bool {
	selected := make(map[string]bool, len(plan.BranchesToDelete))
	for name := range plan.BranchesToDelete {
		if !plan.UnpushedBranches[name] {
			selected[name] = true
		}
	}
	return selected
}
