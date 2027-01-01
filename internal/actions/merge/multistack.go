package merge

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
)

// ExecuteMultiStack performs the multi-stack merge operation.
// It merges multiple independent stacks into a single consolidated branch,
// handling conflicts by skipping entire stacks that conflict.
func ExecuteMultiStack(ctx context.Context, deps Deps, opts MultiStackOptions) (*MultiStackResult, error) {
	eng := deps.Engine
	out := deps.Out

	out.Debug("multistack: starting with opts=%+v", opts)

	// 1. Discover available stacks
	out.Debug("multistack: discovering available stacks")
	stacks, err := DiscoverStacks(ctx, eng)
	if err != nil {
		out.Debug("multistack: failed to discover stacks: %v", err)
		return nil, fmt.Errorf("failed to discover stacks: %w", err)
	}
	out.Debug("multistack: discovered %d stacks", len(stacks))

	if len(stacks) == 0 {
		out.Debug("multistack: no stacks found")
		return nil, errors.New("no independent stacks found rooted at trunk")
	}

	// 2. Filter to selected stacks if provided
	if len(opts.SelectedStacks) > 0 {
		out.Debug("multistack: filtering to selected stacks: %v", opts.SelectedStacks)
		stacks = FilterStacks(stacks, opts.SelectedStacks)
		if len(stacks) == 0 {
			out.Debug("multistack: no matching stacks after filter")
			return nil, errors.New("none of the specified stacks were found")
		}
		out.Debug("multistack: %d stacks after filtering", len(stacks))
	}

	// A --from anchor inherits its source commits even when its source
	// stack was not selected. A matching remote tip cannot make it safe.
	topology := eng.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	for _, stack := range stacks {
		if base := topology.WorktreeDependency(stack.RootBranch); base != "" {
			return nil, fmt.Errorf("worktree %s depends on %s. Land %s first, then restack and submit against %s", stack.RootBranch, base, base, topology.TrunkName())
		}
	}

	out.Info("Combining %d stacks...", len(stacks))
	for _, stack := range stacks {
		out.Info("  - %s (%d branches)", stack.RootBranch, len(stack.AllBranches))
	}

	// 2.5. Validate that all branches match their remote
	// This is critical: if branches differ from remote, the octopus merge uses local SHAs
	// but PRs track remote SHAs, so GitHub won't auto-close individual PRs
	out.Debug("multistack: validating branches match remote")
	if err := validateBranchesMatchRemote(ctx, eng, stacks, out); err != nil {
		out.Debug("multistack: branch validation failed: %v", err)
		return nil, err
	}

	// 3. Execute in worktree to merge stacks
	out.Debug("multistack: creating worktree executor")
	executor := NewMultiStackWorktreeExecutor(eng, out)
	out.Debug("multistack: executing in worktree")
	worktreeResult, err := executor.ExecuteInWorktree(ctx, stacks)
	if err != nil {
		out.Debug("multistack: worktree execution failed: %v", err)
		return nil, fmt.Errorf("failed to execute in worktree: %w", err)
	}
	defer worktreeResult.Cleanup()
	out.Debug("multistack: worktree execution complete, merged=%d, conflicts=%d",
		len(worktreeResult.MergedStacks), len(worktreeResult.ConflictStacks))

	// 4. Check if any stacks merged successfully
	if len(worktreeResult.MergedStacks) == 0 {
		out.Debug("multistack: no stacks merged successfully")
		return nil, errors.New("all stacks have conflicts - nothing to combine")
	}

	// Report results so far
	out.Success("Merged %d stacks successfully", len(worktreeResult.MergedStacks))
	for _, stack := range worktreeResult.MergedStacks {
		out.Info("  + %s", stack.RootBranch)
	}

	if len(worktreeResult.ConflictStacks) > 0 {
		out.Warn("Skipped %d conflicting stacks:", len(worktreeResult.ConflictStacks))
		for _, excluded := range worktreeResult.ConflictStacks {
			out.Warn("  - %s (%s)", excluded.Stack.RootBranch, excluded.Reason)
		}
	}

	result := &MultiStackResult{
		IncludedStacks: worktreeResult.MergedStacks,
		ExcludedStacks: worktreeResult.ConflictStacks,
	}
	consolidationCreated := false
	defer func() {
		if !consolidationCreated {
			unlockConsolidatingStacks(ctx, eng, out, result.IncludedStacks)
		}
	}()

	// 4.5. Generate branch name early and lock individual PRs before CI validation
	// This indicates the PRs are part of a consolidation in progress
	branchName := GenerateMultiStackBranchName()
	out.Debug("multistack: locking individual PRs before CI validation")
	if err := lockAndNotifyMultiStackPRs(ctx, deps, eng, result.IncludedStacks, branchName); err != nil {
		out.Warn("Failed to lock individual PRs: %v", err)
	}

	// 5. Run CI validation if not skipped
	if !opts.SkipLocalCI {
		out.Debug("multistack: running CI validation")
		validator := NewLocalCIValidator(deps.Config, out)
		if !validator.IsConfigured() {
			out.Debug("multistack: CI not configured, skipping")
			out.Warn("CI validation skipped (no ci.command configured)")
		} else {
			// Run CI on merged stacks
			out.Debug("multistack: running CI validation")
			err := validator.Validate(ctx, worktreeResult.WorktreePath)
			if err != nil {
				out.Debug("multistack: CI validation failed: %v", err)
				// CI failed - try binary search to find largest working set
				out.Warn("CI validation failed, searching for working subset...")

				searchResult, searchErr := FindLargestWorkingSet(
					ctx,
					validator,
					executor,
					worktreeResult.WorktreeEngine,
					worktreeResult.WorktreePath,
					worktreeResult.MergedStacks,
				)
				if searchErr != nil {
					out.Debug("multistack: binary search failed: %v", searchErr)
					return nil, fmt.Errorf("binary search failed: %w", searchErr)
				}

				if len(searchResult.WorkingStacks) == 0 {
					out.Debug("multistack: no combination of stacks passes CI")
					return nil, errors.New("no combination of stacks passes CI")
				}

				// Update result with binary search findings
				result.IncludedStacks = searchResult.WorkingStacks
				result.ExcludedStacks = append(result.ExcludedStacks, searchResult.FailedStacks...)
				unlockExcludedMultiStackBranches(ctx, eng, out, searchResult.FailedStacks)

				out.Success("Found %d stacks that pass CI together", len(result.IncludedStacks))
			} else {
				out.Debug("multistack: CI validation passed")
			}
		}
	} else {
		out.Debug("multistack: CI validation skipped (--skip-local-ci)")
	}

	// 6. Create consolidated PR
	out.Debug("multistack: creating consolidated PR")
	prCreator := NewMultiStackPRCreator(deps, worktreeResult.WorktreeEngine)

	out.Info("Creating combined branch: %s", branchName)
	out.Debug("multistack: creating and pushing branch")
	if err := prCreator.CreateAndPushBranch(ctx, branchName); err != nil {
		out.Debug("multistack: failed to create and push branch: %v", err)
		return nil, fmt.Errorf("failed to create and push branch: %w", err)
	}

	out.Info("Creating pull request...")
	out.Debug("multistack: creating PR with %d included stacks, %d excluded stacks",
		len(result.IncludedStacks), len(result.ExcludedStacks))
	pr, err := prCreator.CreatePR(ctx, branchName, result.IncludedStacks, result.ExcludedStacks)
	if err != nil {
		out.Debug("multistack: failed to create PR: %v", err)
		return nil, fmt.Errorf("failed to create PR: %w", err)
	}

	result.PRNumber = pr.Number
	result.PRURL = pr.HTMLURL
	result.BranchName = branchName
	consolidationCreated = true
	unlockExcludedMultiStackBranches(ctx, eng, out, result.ExcludedStacks)

	out.Success("Created PR #%d: %s", pr.Number, pr.HTMLURL)
	out.Debug("multistack: PR created successfully")
	metadata := prCreator.BuildStackMetadata(result.IncludedStacks)
	trailers := metadata.ToTrailers()

	// 7. Optionally wait for CI and auto-merge
	if opts.Wait {
		out.Info("Waiting for CI to pass...")
		out.Debug("multistack: waiting for CI and auto-merge")
		if err := prCreator.WaitAndMerge(ctx, branchName, pr, trailers); err != nil {
			out.Debug("multistack: wait and merge failed: %v", err)
			return nil, fmt.Errorf("failed to wait and merge: %w", err)
		}
		out.Success("PR merged successfully!")
		out.Debug("multistack: merge complete")

		// 8. Clean up individual PRs from all included stacks
		out.Debug("multistack: cleaning up individual PRs")
		var branchNames []string
		for _, stack := range result.IncludedStacks {
			branchNames = append(branchNames, stack.AllBranches...)
		}

		userName, _ := eng.GetUserName(ctx)
		cleaner := NewPRCleaner(deps, eng, PRCleanupConfig{
			Source:                CleanupSourceMultiStack,
			ConsolidationPRNumber: pr.Number,
			UserName:              userName,
		})

		cleanupResult := cleaner.CleanupBranches(ctx, branchNames)
		cleaner.LogResult(cleanupResult)
	} else {
		out.Debug("multistack: enabling auto-merge for fire-and-forget")
		if err := prCreator.EnableAutoMerge(ctx, pr, trailers); err != nil {
			out.Warn("Could not enable automerge: %v", err)
			out.Tip("Enable automerge manually on the PR: %s", pr.HTMLURL)
		} else {
			out.Success("Automerge enabled on PR #%d", pr.Number)
		}
	}

	out.Debug("multistack: completed successfully")
	return result, nil
}

// unlockConsolidatingStacks releases only locks created for multi-stack
// consolidation. User locks and other workflow locks are intentionally left
// untouched.
func unlockConsolidatingStacks(ctx context.Context, eng engine.Engine, out output.Output, stacks []MultiStackInfo) {
	branches := engine.NewBranchesBuilder(0)
	for _, stack := range stacks {
		for _, name := range stack.AllBranches {
			branch := eng.GetBranch(name)
			if branch.LockReason() == engine.LockReasonConsolidating {
				branches.Add(branch)
			}
		}
	}
	if selected := branches.Build(); len(selected) > 0 {
		if _, err := eng.SetLocked(context.WithoutCancel(ctx), selected, engine.LockReasonNone); err != nil {
			out.Warn("Failed to unlock excluded multi-stack branches: %v", err)
		}
	}
}

func unlockExcludedMultiStackBranches(ctx context.Context, eng engine.Engine, out output.Output, excluded []MultiStackExcluded) {
	stacks := make([]MultiStackInfo, 0, len(excluded))
	for _, item := range excluded {
		stacks = append(stacks, item.Stack)
	}
	unlockConsolidatingStacks(ctx, eng, out, stacks)
}

// validateBranchesMatchRemote checks that all branches in the stacks match their remote.
// This is critical for shipping: if local differs from remote, the octopus merge
// will use local SHAs but PRs track remote SHAs, so GitHub won't auto-close them.
func validateBranchesMatchRemote(ctx context.Context, eng engine.Engine, stacks []MultiStackInfo, out interface{ Warn(string, ...any) }) error {
	var mismatchedBranches []string
	branchBuilder := engine.NewBranchesBuilder(0)
	for _, stack := range stacks {
		for _, branchName := range stack.AllBranches {
			branchBuilder.Add(eng.GetBranch(branchName))
		}
	}
	remoteCtx, cancelRemote := git.WithRemoteOperationTimeout(ctx)
	defer cancelRemote()
	remoteStatuses := eng.ReadBranchRemoteStatuses(remoteCtx, branchBuilder.Build())

	for _, stack := range stacks {
		for _, branchName := range stack.AllBranches {
			branch := eng.GetBranch(branchName)
			if !remoteStatuses.ForBranch(branch).Matches() {
				mismatchedBranches = append(mismatchedBranches, branchName)
			}
		}
	}

	if len(mismatchedBranches) > 0 {
		for _, branch := range mismatchedBranches {
			out.Warn("Branch %s differs from remote", branch)
		}
		return fmt.Errorf("cannot ship: %d branch(es) differ from remote - push changes before shipping", len(mismatchedBranches))
	}

	return nil
}

// lockAndNotifyMultiStackPRs locks every branch of the included stacks and
// marks them as shipping through the consolidation branch.
func lockAndNotifyMultiStackPRs(ctx context.Context, deps Deps, eng engine.Engine, includedStacks []MultiStackInfo, consolidationBranch string) error {
	var branchNames []string
	for _, stack := range includedStacks {
		branchNames = append(branchNames, stack.AllBranches...)
	}
	return lockAndMarkConsolidating(ctx, deps, eng, branchNames, consolidationBranch)
}
