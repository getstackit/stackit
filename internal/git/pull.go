package git

import (
	"context"
	"fmt"
)

// PullResult represents the result of a pull operation
type PullResult int

const (
	// PullDone indicates the pull was successful
	PullDone PullResult = iota
	// PullUnneeded indicates no pull was needed
	PullUnneeded
	// PullConflict indicates a conflict occurred during pull
	PullConflict
)

// BranchFetchRefspec builds the refspec used to fetch a remote branch into its
// remote-tracking ref. The leading '+' forces the update so a force-pushed
// remote branch (whose new tip is not a descendant of the previously fetched
// tip) still updates refs/remotes/<remote>/<branch>, instead of failing the
// fetch as a non-fast-forward update. This mirrors the '+' in Git's default
// "+refs/heads/*:refs/remotes/origin/*" fetch refspec.
func BranchFetchRefspec(remote, branch string) string {
	return "+" + BranchRefName(branch) + ":" + RemoteBranchRefName(remote, branch)
}

func (r *runner) PullBranch(ctx context.Context, remote, branchName string) (PullResult, error) {
	// Worktree sessions and similar ephemeral setups intentionally have no
	// remote configured; UpdateBranchFromRemote already tolerates that via
	// missing remote-tracking revision handling. Skip the fetch attempt entirely in that
	// case rather than surfacing "remote not configured" as a pull failure.
	if !r.remoteConfigured(ctx, remote) {
		return r.UpdateBranchFromRemote(ctx, remote, branchName)
	}

	// Fetch with explicit refspec to update the remote-tracking branch.
	// This ensures refs/remotes/<remote>/<branch> is actually updated.
	refspec := BranchFetchRefspec(remote, branchName)
	if err := r.fetchRemoteRefSpecs(ctx, remote, []string{refspec}); err != nil {
		return PullConflict, fmt.Errorf("failed to fetch %s from %s: %w", branchName, remote, err)
	}

	return r.UpdateBranchFromRemote(ctx, remote, branchName)
}

func (r *runner) UpdateBranchFromRemote(ctx context.Context, remote, branchName string) (PullResult, error) {
	// Get the SHA of the local branch
	oldRev, err := r.ReadRevisions(ctx, branchName).One()
	if err != nil {
		return PullConflict, fmt.Errorf("failed to get local revision for %s: %w", branchName, err)
	}

	// Get the SHA of the remote branch
	remoteRev, err := r.ReadRevisions(ctx, RemoteBranchRefName(remote, branchName)).One()
	if err != nil {
		// If we can't get remote rev, we can't pull, but it might just be because there's no remote
		return PullUnneeded, nil //nolint:nilerr
	}

	if oldRev == remoteRev {
		return PullUnneeded, nil
	}

	// Check if it's a fast-forward (remote is ahead of local)
	isRemoteAhead, err := r.IsAncestor(ctx, oldRev, remoteRev)
	if err == nil && isRemoteAhead {
		// A ref update is global, but the checked-out worktree's index and
		// working directory are local. Never move a checked-out branch unless
		// its holder is known clean and can be reset immediately afterwards.
		// Importantly, an inspection failure is unsafe too: it must not silently
		// turn into a ref move that strands an unknown worktree on old content.
		worktrees, err := r.ListWorktrees(ctx)
		if err != nil {
			return PullConflict, fmt.Errorf("refusing to update %s: cannot inspect worktrees: %w", branchName, err)
		}
		worktreePath := worktrees.PathForBranch(branchName)
		if worktreePath != "" {
			if blocker := r.WorktreeResetBlocker(ctx, worktreePath, remoteRev); blocker != "" {
				return PullConflict, &WorktreeHeldError{Branch: branchName, WorktreePath: worktreePath, Reason: blocker}
			}
		}

		move := BranchRefUpdate{Branch: branchName, ExpectedOld: oldRev, NewRevision: remoteRev}
		if err := PublishBranchCheckout(ctx, r, worktreePath, move); err != nil {
			return PullConflict, err
		}

		return PullDone, nil
	}

	// Check if local is already ahead of remote
	isLocalAhead, _ := r.IsAncestor(ctx, remoteRev, oldRev)
	if isLocalAhead {
		return PullUnneeded, nil
	}

	// Otherwise they have diverged
	return PullConflict, nil
}

func (r *runner) FetchRefs(ctx context.Context, remote string, refspecs ...string) error {
	return r.fetchRemoteRefSpecs(ctx, remote, refspecs)
}
