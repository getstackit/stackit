// Package submit provides functionality for submitting stacked branches as pull requests.
package submit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/output"
)

// refreshPRInfo reports whether branch metadata may have changed.
func refreshPRInfo(ctx context.Context, deps Deps, branches []string) (bool, error) {
	eng := deps.Engine

	// Sync PR info first
	repo, err := eng.GetRepoInfo(ctx)
	if err != nil {
		return false, err
	}
	if repo.IsHosted() {
		// Collect updates from the callback (which may be called concurrently in the
		// REST fallback) then write all PR info in one atomic batch.
		remoteCtx, cancelRemote := git.WithRemoteOperationTimeout(ctx)
		var mu sync.Mutex
		updates := make(map[string]*engine.PrInfo)
		if err := github.SyncPrInfo(remoteCtx, deps.GHRunner, branches, github.Repo{Owner: repo.Owner, Name: repo.Name}, func(name string, prInfo *github.PullRequestInfo) {
			info := actions.RefreshedPR(eng.GetBranch(name), prInfo)
			mu.Lock()
			updates[name] = info
			mu.Unlock()
		}); err != nil {
			// Non-fatal, continue
			deps.Out.Debug("Failed to sync PR info: %v", err)
		}
		cancelRemote()
		if err := eng.BatchUpsertPrInfo(ctx, updates); err != nil {
			deps.Out.Debug("Failed to update PR info: %v", err)
		}
	}

	return repo.IsHosted(), nil
}

// validateBaseRevisions ensures that for each branch:
// 1. Its parent is trunk, OR
// 2. We are submitting its parent before it and it does not need restacking, OR
// 3. Its base matches the existing head for its parent's PR
//
// A branch that fails 2 or 3 is pruned from the submission along with its
// descendants (a child cannot be submitted against a parent state that isn't
// being pushed), so the rest of the stack still submits. Returns the
// submittable subset in the original order; errors only when it is empty.
func (h *submission) validateBaseRevisions(ctx context.Context, branches []string, eng engine.BranchReader, topology *engine.StackSnapshot, out output.Output) ([]string, error) {
	validatedBranches := make(map[string]bool)
	prunedBranches := make(map[string]bool)
	skip := func(name, reason string) {
		prunedBranches[name] = true
		b := h.branch(name)
		b.Status = string(StatusSkipped)
		b.SkipReason = reason
	}

	// Read remote status for every parent at most once, and only if a branch
	// actually needs it, so a stack whose parents are all trunk or in-list stays
	// offline. When needed, all parents are read in a single ls-remote instead
	// of one per branch.
	var (
		remoteStatuses engine.BranchRemoteStatuses
		remoteRead     bool
	)
	parentRemoteStatuses := func() engine.BranchRemoteStatuses {
		if !remoteRead {
			parentBranches := engine.NewBranchesBuilder(len(branches))
			for _, branchName := range branches {
				parentBranches.Add(eng.GetBranch(topology.PRBase(branchName)))
			}
			remoteCtx, cancelRemote := git.WithRemoteOperationTimeout(ctx)
			remoteStatuses = eng.ReadBranchRemoteStatuses(remoteCtx, parentBranches.Build())
			cancelRemote()
			remoteRead = true
		}
		return remoteStatuses
	}

	// Resolve up-to-date status for every branch in one batched parent-revision
	// read instead of a per-branch IsBranchUpToDate() inside the loop (each of
	// which would shell a separate `git rev-parse` for the parent).
	branchObjs := make(engine.Branches, 0, len(branches))
	for _, branchName := range branches {
		branchObjs = append(branchObjs, eng.GetBranch(branchName))
	}
	statuses := eng.ReadBranchStatuses(ctx, branchObjs)

	kept := make([]string, 0, len(branches))
	for _, branchName := range branches {
		branch := eng.GetBranch(branchName)
		parentBranch := eng.GetBranch(topology.PRBase(branchName))
		parentBranchName := parentBranch.Name()
		switch {
		case prunedBranches[parentBranchName]:
			// Parent was pruned from this submission; the child cannot be
			// pushed against a base that isn't being submitted.
			skip(branchName, fmt.Sprintf("Parent %s was skipped", parentBranchName))
			out.Warn("Skipping %s — its parent %s was skipped.",
				output.BranchName(branchName), output.BranchName(parentBranchName))
			continue
		case parentBranch.IsTrunk():
			if !statuses.IsUpToDate(branch) {
				out.Warn("%s is behind trunk and may conflict on merge — run 'stackit sync' and 'stackit restack' to update it.",
					output.BranchName(branchName))
			}
		case validatedBranches[parentBranchName]:
			// Parent is in the submission list
			if !statuses.IsUpToDate(branch) {
				if b, ok := topology.Branch(branchName); ok && canRefreshParent(ctx, eng, b, parentBranchName) {
					quote := func(name string) string { return "'" + strings.ReplaceAll(name, "'", "'\\''") + "'" }
					reason := fmt.Sprintf("Parent already included. Refresh metadata with stackit track %s --parent %s --no-interactive", quote(branchName), quote(parentBranchName))
					skip(branchName, reason)
					out.Warn("Skipping %s — %s, then submit again.", output.BranchName(branchName), reason)
					continue
				}
				skip(branchName, fmt.Sprintf("Needs a restack on %s", parentBranchName))
				out.Warn("Skipping %s — it has not been restacked on its parent %s. Run 'stackit restack', then submit again.",
					output.BranchName(branchName), output.BranchName(parentBranchName))
				continue
			}
		default:
			// Parent is not in submission list
			if !parentRemoteStatuses().ForBranch(parentBranch).Matches() {
				skip(branchName, fmt.Sprintf("Base does not match remote parent %s", parentBranchName))
				out.Warn("Skipping %s — its base does not match its parent %s on the remote. Use 'stackit submit --stack' to include its ancestors.",
					output.BranchName(branchName), output.BranchName(parentBranchName))
				continue
			}
		}

		validatedBranches[branchName] = true
		kept = append(kept, branchName)
	}

	if len(kept) == 0 {
		return nil, errors.New("no submittable branches: every branch in scope needs a restack first. Run 'stackit restack', then submit again")
	}
	return kept, nil
}

// warnMergedOrClosedBranches checks for merged/closed PRs and warns about them
func warnMergedOrClosedBranches(branches []string, eng engine.BranchReader, out output.Output) {
	mergedOrClosedBranches := []string{}
	for _, branchName := range branches {
		branch := eng.GetBranch(branchName)
		prInfo, err := eng.GetPrInfo(branch)
		if err != nil {
			continue
		}
		if prInfo != nil && (prInfo.State == git.PRStateMerged || prInfo.State == git.PRStateClosed) {
			mergedOrClosedBranches = append(mergedOrClosedBranches, branchName)
		}
	}

	if len(mergedOrClosedBranches) == 0 {
		return
	}

	hasMultiple := len(mergedOrClosedBranches) > 1
	out.Warn("PR%s for the following branch%s already been merged or closed:", actions.PluralSuffix("PR", hasMultiple), actions.PluralSuffix("branch", hasMultiple))
	for _, b := range mergedOrClosedBranches {
		out.Warn("▸ %s", b)
	}
	out.Tip("Run 'stackit sync' to delete merged/closed branches and rebase their children.")

	// For now, we'll allow creating new PRs (non-interactive mode)
	// In interactive mode, we would prompt here
	// TODO: Add interactive prompt when needed
	// Note: We used to clear PR info here, but mutation requires mutation interface.
	for _, branchName := range mergedOrClosedBranches {
		out.Debug("Branch %s already has a merged/closed PR", branchName)
	}
}

// Only suggest a metadata repair if the recorded revision is on the
// configured parent's history and the child contains the current parent.
// Git ancestry includes second parents of conflict-resolution merges.
func canRefreshParent(ctx context.Context, eng engine.BranchReader, b engine.BranchSnapshot, parent string) bool {
	if b.Parent != parent || b.ParentBranchRevision == "" {
		return false
	}
	if info := b.PRInfo(); info != nil && info.Base != "" && info.Base != parent {
		return false
	}
	head, err := eng.GetRevision(ctx, eng.GetBranch(parent))
	if err != nil || head == b.ParentBranchRevision {
		return false
	}
	advanced, err := eng.IsAncestor(ctx, b.ParentBranchRevision, head)
	if err != nil || !advanced {
		return false
	}
	included, err := eng.IsAncestor(ctx, head, "refs/heads/"+b.Name)
	return err == nil && included
}
