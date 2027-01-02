package absorb

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

// IsAbsorbInProgress requires a stash owned by this worktree. A normal
// detached checkout has no relationship to absorb.
func IsAbsorbInProgress(ctx context.Context, deps Deps) bool {
	eng := deps.Engine
	if eng.IsRebaseInProgress(ctx) || eng.IsMergeInProgress(ctx) {
		return false
	}
	saved, err := eng.PendingAbsorb(ctx)
	return err == nil && saved.SHA != ""
}

// ShowConflict shows information about what absorb would do and helps diagnose conflicts.
// This is useful when absorb fails and you want to understand what was being attempted.
func ShowConflict(ctx context.Context, deps Deps) error {
	eng, out := deps.Engine, deps.Out

	// Check if we're in a detached HEAD state (might be mid-absorb failure)
	if eng.CurrentBranch(ctx) == nil {
		out.Warn("Repository is in detached HEAD state.")
		if IsAbsorbInProgress(ctx, deps) {
			out.Info("Run 'stackit abort' to recover the saved absorb changes.")
		}
		out.Info("")

		// Show unmerged files if any
		unmerged, _ := eng.GetUnmergedFiles(ctx)
		if len(unmerged) > 0 {
			out.Info("Unmerged files:")
			for _, file := range unmerged {
				out.Info("  - %s", file)
			}
			out.Info("")
		}
		return nil
	}

	// Check for staged changes
	hasStaged, err := eng.HasStagedChanges(ctx)
	if err != nil {
		return fmt.Errorf("failed to check staged changes: %w", err)
	}

	if !hasStaged {
		out.Info("No staged changes to analyze.")
		out.Info("Stage some changes first, then run 'stackit absorb --dry-run' to see where they would go.")
		return nil
	}

	// Show what absorb would do (dry run)
	out.Info("Analyzing staged changes...\n")

	// Parse staged hunks
	hunks, err := eng.ParseStagedHunks(ctx)
	if err != nil {
		return fmt.Errorf("failed to parse staged hunks: %w", err)
	}

	if len(hunks) == 0 {
		out.Info("No hunks found in staged changes.")
		return nil
	}

	// Show the staged changes
	out.Info("Staged changes:")
	fileHunks := make(map[string][]git.Hunk)
	for _, hunk := range hunks {
		fileHunks[hunk.File] = append(fileHunks[hunk.File], hunk)
	}
	for file, hunks := range fileHunks {
		out.Info("  %s:", file)
		for _, hunk := range hunks {
			out.Info("    lines %d-%d", hunk.NewStart, hunk.NewStart+hunk.NewCount-1)
		}
	}
	out.Info("")

	// Get current branch info
	currentBranchObj := eng.CurrentBranch(ctx)
	if currentBranchObj == nil {
		return errors.New("not on a tracked branch")
	}

	// Build StackGraph for efficient traversals
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)

	// Get downstack commits
	downstackBranches := graph.Downstack(*currentBranchObj, engine.IncludeCurrentBranch)

	out.Info("Stack (bottom to top):")
	for _, branch := range downstackBranches {
		marker := "  "
		if branch.Name() == currentBranchObj.Name() {
			marker = "* "
		}
		out.Info("%s%s", marker, branch.Name())
	}
	out.Info("")

	out.Info("To see where changes would be absorbed:")
	out.Info("  stackit absorb --dry-run")
	out.Info("")
	out.Info("If absorb fails with conflicts, consider:")
	out.Info("  1. Manually checkout the target branch and apply the change")
	out.Info("  2. Split the change into smaller pieces with 'git add -p'")
	out.Info("  3. Create a new commit instead with 'stackit create'")

	return nil
}

// Abort restores only this worktree's pending absorb. Never discard edits
// the user may have made since the command stopped.
func Abort(ctx context.Context, deps Deps) error {
	eng := deps.Engine
	saved, err := eng.PendingAbsorb(ctx)
	if err != nil {
		return err
	}
	if saved.SHA == "" {
		deps.Out.Info("No absorb operation in progress.")
		return nil
	}
	status, err := eng.GetWorkingTreeStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Clean() && (saved.Legacy || eng.CurrentBranch(ctx) == nil) {
		return fmt.Errorf("save your local changes before aborting. Absorb stash %s is intact", saved.SHA)
	}
	if eng.CurrentBranch(ctx) == nil {
		if err := eng.CheckoutBranch(ctx, eng.GetBranch(saved.Branch)); err != nil {
			return err
		}
	}
	if err := eng.RestoreAbsorb(ctx, saved); err != nil {
		return err
	}
	deps.Out.Info("Restored absorb changes on %s.", saved.Branch)
	if saved.Legacy {
		deps.Out.Warn("The older absorb stash is still in the shared stash list. Verify the restored files, then locate %s with git stash list --format='%%gd %%H' and drop that entry before absorbing again.", saved.SHA)
	}
	return nil
}
