package merge

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/actions/submit"
	"github.com/getstackit/stackit/internal/actions/sync"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

// DrainOptions configures Drain.
type DrainOptions struct {
	// Plan is the bottom-up plan the caller showed and confirmed. Its
	// BranchesToMerge are locked for the duration of the drain.
	Plan *Plan
	// TargetBranch and Scope select the stack to re-plan on each iteration.
	TargetBranch string
	Scope        string
	Force        bool
	// Limit caps the number of PRs to merge (0 = all).
	Limit int
	// MergeMethod is the resolved merge method used for every PR.
	MergeMethod github.MergeMethod
}

// DrainResult reports what Drain did.
type DrainResult struct {
	Merged int
}

// Drain merges the stack's PRs bottom-up, one at a time, waiting for each to
// land before moving on. After every merge it checks out trunk, syncs with a
// restack scoped to the remaining branches, and publishes those branches so
// the next PR sees its new base.
//
// A restack conflict in a drain branch is a hard error; drain never enters the
// conflict workflow (see PostMergeSync). Branches are locked with
// LockReasonDraining for the duration and unlocked on return.
func Drain(ctx context.Context, deps Deps, opts DrainOptions, handler ProgressHandler) (DrainResult, error) {
	eng := deps.Engine
	result := DrainResult{}
	if opts.Plan == nil || len(opts.Plan.BranchesToMerge) == 0 {
		return result, nil
	}

	displayTotal := len(opts.Plan.BranchesToMerge)
	if opts.Limit > 0 {
		displayTotal = opts.Limit
	}

	// Lock all drain branches to prevent external modification
	branchesToLock := make([]engine.Branch, len(opts.Plan.BranchesToMerge))
	for i, b := range opts.Plan.BranchesToMerge {
		branchesToLock[i] = eng.GetBranch(b.BranchName)
	}
	if _, err := eng.SetLocked(ctx, branchesToLock, engine.LockReasonDraining); err != nil {
		return result, fmt.Errorf("failed to lock drain branches: %w", err)
	}
	defer unlockDrainBranches(ctx, eng, opts.Plan.BranchesToMerge)

	for opts.Limit == 0 || result.Merged < opts.Limit {
		// Re-read state each iteration (branches change after merges + sync)
		plan, _, err := CreateMergePlan(ctx, eng, deps.Out, deps.GitHub(), CreatePlanOptions{
			Strategy:     StrategyBottomUp,
			Force:        opts.Force,
			TargetBranch: opts.TargetBranch,
			Scope:        opts.Scope,
		})
		if err != nil {
			// After merging some PRs, "not on a branch" or "on trunk" can happen
			// if post-merge sync moved us. This is expected when stack is fully drained.
			if result.Merged > 0 {
				handler.OnProgress(DrainStoppedEvent{Merged: result.Merged, Reason: err})
				break
			}
			return result, err
		}

		if len(plan.BranchesToMerge) == 0 {
			break
		}

		bottomPR := plan.BranchesToMerge[0]
		handler.OnProgress(DrainPRStartedEvent{
			BranchName: bottomPR.BranchName,
			PRNumber:   bottomPR.PRNumber,
			Position:   result.Merged + 1,
			Total:      displayTotal,
		})

		// Drain always waits for each PR to merge before proceeding.
		if _, err := MergePR(ctx, deps, MergePROptions{
			BranchName:  bottomPR.BranchName,
			PRNumber:    bottomPR.PRNumber,
			MergeMethod: opts.MergeMethod,
			Wait:        true,
		}, handler); err != nil {
			return result, err
		}

		result.Merged++

		if err := syncAfterDrainMerge(ctx, deps, bottomPR.PRNumber, plan.BranchesToMerge[1:], handler); err != nil {
			return result, err
		}
	}

	return result, nil
}

// syncAfterDrainMerge checks out trunk, restacks the remaining drain branches,
// and publishes them.
func syncAfterDrainMerge(ctx context.Context, deps Deps, mergedPR git.PRNumber, remaining []BranchMergeInfo, handler ProgressHandler) error {
	handler.OnProgress(DrainSyncingEvent{PRNumber: mergedPR})

	// Everything after the PR we just merged
	restackScope := remainingBranchNames(remaining)

	syncResult, err := PostMergeSync(ctx, deps, PostMergeSyncOptions{RestackScope: restackScope}, func() sync.Handler {
		return &sync.NullHandler{}
	})
	if err != nil {
		if checkoutErr, ok := errors.AsType[*PostMergeCheckoutError](err); ok {
			return fmt.Errorf("post-merge checkout trunk failed after PR #%d: %w", mergedPR, checkoutErr.Err)
		}
		return fmt.Errorf("post-merge sync failed after PR #%d: %w", mergedPR, err)
	}

	if issues := syncResult.Summary.RemoteIssues; len(issues) > 0 {
		return fmt.Errorf("could not sync %s with remote — resolve before continuing drain", issues[0].Branch)
	}

	// Check for conflicts in drain branches — hard error
	if len(syncResult.Summary.ConflictBranches) > 0 {
		return fmt.Errorf("restack conflict in %s — resolve before continuing drain", syncResult.Summary.ConflictBranches[0])
	}

	// GitHub can finish its own restack during sync. Reuse only heads
	// that matched the local stack when we planned this merge.
	if len(restackScope) > 0 {
		var adopted engine.RevisionMap
		if deps.Submit.Config != nil && deps.Submit.Config.GitHubStack() {
			before := make(engine.RevisionMap)
			for _, branch := range remaining {
				if branch.MatchesRemote && branch.remoteTip != "" {
					before[branch.BranchName] = branch.remoteTip
				}
			}
			adopted, err = deps.Engine.ReuseDrainRestack(ctx, restackScope, before)
			if errors.Is(err, engine.ErrRemoteRestackMismatch) {
				// Local refs are restacked but nothing was pushed. Name the
				// way forward, since rerunning drain alone would stop again.
				return fmt.Errorf("after PR #%d merged: %w\n"+
					"Nothing was pushed. Compare the branches with their origin/ copies. If the local restack is right, "+
					"run 'stackit submit --stack --update-only --branch %s' to publish it, then 'stackit merge drain' to continue",
					mergedPR, err, restackScope[0])
			}
			if err != nil {
				return fmt.Errorf("checking remote restack after PR #%d: %w", mergedPR, err)
			}
		}
		if err := pushDrainedBranches(ctx, deps.Submit, restackScope, adopted, handler); err != nil {
			return fmt.Errorf("post-merge push failed after PR #%d: %w", mergedPR, err)
		}
	}
	return nil
}

// pushDrainedBranches publishes the branches the post-merge restack rewrote, so
// the remote matches what drain just did locally.
//
// Goes through submit rather than pushing refs directly: submit already pushes
// branch heads with the right force-with-lease, pushes metadata refs, and
// retargets each PR's base. UpdateOnly keeps it to branches that already have a
// PR — a drain must never open one — and NoEdit keeps it silent about
// titles and descriptions, which are not drain's business to change.
func pushDrainedBranches(ctx context.Context, submitDeps submit.Deps, branchNames []string, adopted engine.RevisionMap, handler ProgressHandler) error {
	return submit.Action(ctx, submitDeps, submit.Options{
		// branchNames[0] is the next PR to merge and needs pushing itself, so
		// the range has to include it as well as its descendants.
		Branch:     branchNames[0],
		StackRange: engine.StackRangeUpstack(engine.IncludeCurrentBranch),
		UpdateOnly: true,
		// Even matching heads need the new parent metadata for stack-order CI.
		Always:        adopted != nil,
		VerifiedHeads: adopted,
		NoEdit:        true,
	}, &drainSubmitHandler{progress: handler})
}

// drainSubmitHandler forwards per-branch results of drain's nested submit as
// progress events, without prompting.
type drainSubmitHandler struct {
	progress ProgressHandler
}

func (h *drainSubmitHandler) OnEvent(e submit.Event) {
	switch ev := e.(type) {
	case submit.BranchProgressEvent:
		switch ev.Status {
		case submit.StatusDone:
			h.progress.OnProgress(DrainBranchPushedEvent{BranchName: ev.BranchName, URL: ev.URL})
		case submit.StatusError:
			h.progress.OnProgress(DrainBranchPushedEvent{BranchName: ev.BranchName, Failed: true, Err: ev.Error})
		}
	// Native GitHub Stack changes are easy to miss: a dissolved or unsynced
	// stack leaves every PR working but silently unstacked on GitHub.
	case submit.BranchWarningEvent:
		h.progress.OnProgress(DrainWarningEvent{BranchName: ev.BranchName, Message: ev.Warning})
	case submit.GitHubStackSkippedEvent:
		h.progress.OnProgress(DrainWarningEvent{Message: "Skipped native GitHub Stack sync: " + ev.Reason})
	case submit.GitHubStackSyncedEvent:
		h.progress.OnProgress(DrainGitHubStackSyncedEvent{Number: ev.Number, PullRequests: ev.PullRequests, Action: ev.Action})
	}
}

func (h *drainSubmitHandler) Confirm(_ string, defaultYes bool) (bool, error) {
	return defaultYes, nil
}

func (h *drainSubmitHandler) IsInteractive() bool { return false }

// remainingBranchNames extracts branch names from a slice of BranchMergeInfo.
func remainingBranchNames(branches []BranchMergeInfo) []string {
	names := make([]string, len(branches))
	for i, b := range branches {
		names[i] = b.BranchName
	}
	return names
}

// drainUnlockEngine is the engine surface needed to release drain locks.
type drainUnlockEngine interface {
	GetBranch(branchName string) engine.Branch
	SetLocked(ctx context.Context, branches engine.Branches, reason engine.LockReason) (engine.BatchLockResult, error)
}

// unlockDrainBranches unlocks any remaining drain-locked branches that still exist.
func unlockDrainBranches(ctx context.Context, eng drainUnlockEngine, branches []BranchMergeInfo) {
	var toUnlock []engine.Branch
	for _, b := range branches {
		branch := eng.GetBranch(b.BranchName)
		if branch.IsTracked() && branch.LockReason() == engine.LockReasonDraining {
			toUnlock = append(toUnlock, branch)
		}
	}
	if len(toUnlock) > 0 {
		_, _ = eng.SetLocked(context.WithoutCancel(ctx), toUnlock, engine.LockReasonNone)
	}
}
