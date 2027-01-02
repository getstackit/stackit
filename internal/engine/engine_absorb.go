package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

// AbsorbBranch binds the requested patches to the exact history reviewed
// by the caller. Commits are newest first.
type AbsorbBranch struct {
	Branch  Branch
	Commits []git.CommitNode
	Hunks   map[string][]git.Hunk
}

// ApplyAbsorb prepares every replacement before moving any branch. A patch
// assigned to an incompatible destination must not leave earlier fixes
// half-applied. Publication and the follow-up restack are separate steps.
func (e *engineImpl) ApplyAbsorb(ctx context.Context, plans []AbsorbBranch, saved *AbsorbStash, applied git.Hunks) (bool, error) {
	// The recovery stash excludes ignored files. A parent or intermediate
	// commit may track one even if no final tree does. Keep the entire
	// replay off the user's checkout, including failed cherry-picks.
	scratchPath, cleanup, err := e.CreateTemporaryWorktreeWithOptions(ctx, "HEAD", "stackit-absorb-*", WorktreeCheckoutShallow, WorktreePruneSkip)
	if err != nil {
		return false, err
	}
	defer cleanup()
	cleanupCtx := context.WithoutCancel(ctx)
	defer func() { _ = e.git.ForceRemoveWorktree(cleanupCtx, scratchPath) }()
	scratch := git.NewRunnerWithPath(scratchPath.String(), nil)

	updates := make([]git.RefUpdate, 0, len(plans)+1)
	var refreshTip string
	for _, plan := range plans {
		name := plan.Branch.Name()
		if len(plan.Commits) == 0 {
			return false, fmt.Errorf("branch %s has no commits", name)
		}
		tip, err := e.prepareAbsorb(ctx, scratch, plan)
		if err != nil {
			return false, fmt.Errorf("failed to apply hunks to branch %s: %w", name, err)
		}
		if name == saved.Branch {
			refreshTip = tip
		}
		updates = append(updates, git.RefUpdate{RefName: git.BranchRefName(name), OldSHA: plan.Commits[0].SHA, NewSHA: tip})
	}

	// Preflight every final tree before publishing any of them. This
	// includes the invoking checkout, which stays on its original branch.
	worktrees, err := e.git.ListWorktrees(ctx)
	if err != nil {
		return false, fmt.Errorf("cannot inspect worktrees: %w", err)
	}
	for i, plan := range plans {
		name := plan.Branch.Name()
		if holder := worktrees.PathForBranch(name); holder != "" {
			if reason := e.git.WorktreeResetBlocker(ctx, holder, updates[i].NewSHA); reason != "" {
				return false, fmt.Errorf("refusing to rewrite %s: worktree %s %s", name, holder, reason)
			}
		}
	}
	// Publish the remaining stash in the same transaction, so a restart
	// always observes the right patch for the visible branch tips.
	pending, err := e.remainingStash(ctx, *saved, applied, refreshTip)
	if err != nil {
		return false, err
	}
	updates = append(updates, git.RefUpdate{RefName: saved.ref, OldSHA: saved.SHA, NewSHA: pending.SHA})
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := e.git.UpdateRefs(cleanupCtx, updates, "stackit absorb"); err != nil {
		return false, err
	}
	*saved = pending
	for i, plan := range plans {
		if path := worktrees.PathForBranch(plan.Branch.Name()); path != "" {
			// Two-tree checkout also protects tracked edits made since the clean check.
			if _, err := e.git.Run(cleanupCtx, "-C", path.String(), "read-tree", "-u", "-m", updates[i].OldSHA, updates[i].NewSHA); err != nil {
				return true, fmt.Errorf("absorbed changes but could not refresh worktree %s: %w", path, err)
			}
		}
	}
	return true, nil
}

func (e *engineImpl) prepareAbsorb(ctx context.Context, scratch git.Runner, plan AbsorbBranch) (string, error) {
	meta, err := e.readMetadata(plan.Branch.Name())
	if err != nil {
		return "", err
	}
	if meta.GetParentBranchRevision() == nil {
		return "", fmt.Errorf("branch %s has no parent revision", plan.Branch.Name())
	}
	if err := scratch.HardReset(ctx, *meta.GetParentBranchRevision()); err != nil {
		return "", err
	}
	for _, commit := range slices.Backward(plan.Commits) {
		if err := scratch.CherryPickSimple(ctx, commit.SHA); err != nil {
			return "", fmt.Errorf("failed to cherry-pick %s: %w", commit.SHA[:8], err)
		}
		if hunks := plan.Hunks[commit.SHA]; len(hunks) > 0 {
			if err := applyHunksForCommit(ctx, scratch, commit.SHA, hunks); err != nil {
				return "", err
			}
		}
	}
	return scratch.ReadRevisions(ctx, "HEAD").One()
}

// applyHunksForCommit writes hunks to a patch file, applies it to the current
// worktree/index, and amends the current commit. The temp directory is scoped
// to this call so it's cleaned up per commit instead of accumulating across
// every commit in the branch until ApplyAbsorb returns.
func applyHunksForCommit(ctx context.Context, scratch git.Runner, commitSHA string, hunks []git.Hunk) error {
	tmpDir, err := os.MkdirTemp("", fmt.Sprintf("stackit-absorb-%s-*", commitSHA[:8]))
	if err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	patchFile := filepath.Join(tmpDir, "hunks.patch")
	if err := os.WriteFile(patchFile, []byte(git.Hunks(hunks).Patch()), 0600); err != nil {
		return fmt.Errorf("failed to write hunks patch: %w", err)
	}

	// Apply hunks to the worktree and index using --3way for better conflict handling
	// --3way allows git to fall back to three-way merge when the patch context doesn't match exactly
	if err := scratch.ApplyPatch(ctx, patchFile, git.PatchApplyThreeWay); err != nil {
		return fmt.Errorf("failed to apply hunks for commit %s: %w", commitSHA[:8], err)
	}

	// Check for merge conflicts - git apply --3way can succeed but leave conflicts
	unmerged, _ := scratch.GetUnmergedFiles(ctx)
	if len(unmerged) > 0 {
		// There are unmerged files - this means --3way resulted in conflicts
		conflictFiles := strings.Join(unmerged, "\n")
		return fmt.Errorf("merge conflict while applying hunks for commit %s. Conflicting files:\n%s\n\nThe changes could not be automatically merged. Consider manually applying the changes or splitting them into separate commits", commitSHA[:8], conflictFiles)
	}

	// Amend the commit
	if err := scratch.CommitAmendNoEdit(ctx); err != nil {
		return fmt.Errorf("failed to amend commit %s: %w", commitSHA[:8], err)
	}
	return nil
}
