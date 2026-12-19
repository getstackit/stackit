package engine

import (
	"context"

	"github.com/getstackit/stackit/internal/git"
)

// IsLandedReplay proves that a divergent local branch is a replay of the
// published commits on a newer trunk. Missing objects or ambiguous histories
// must leave the unpushed-work guard in place.
func (e *engineImpl) IsLandedReplay(ctx context.Context, branch Branch, status BranchRemoteStatus) bool {
	if !status.Diverged() || status.CommonAncestor == "" {
		return false
	}
	trunk := e.TrunkRemoteState(ctx)
	if !trunk.HasRemoteRef || trunk.LocalSha != trunk.RemoteSha {
		return false
	}
	landed, err := e.git.IsAncestor(ctx, status.RemoteSha, trunk.LocalSha)
	if err != nil || !landed {
		return false
	}
	base, err := e.git.GetMergeBase(ctx, status.LocalSha, trunk.LocalSha)
	if err != nil || base == status.CommonAncestor {
		return false
	}
	if !e.sameChanges(ctx, git.RevRange{Base: base, Head: status.LocalSha},
		git.RevRange{Base: status.CommonAncestor, Head: status.RemoteSha}) {
		return false
	}
	// Sync may have prefetched the status before other local operations.
	tip, err := branch.Revision(ctx)
	return err == nil && tip == status.LocalSha
}

// sameChanges compares ordered, nonempty linear histories. Raw diffs include
// exact blob IDs and modes, even for binary files and whitespace-only edits.
// A patch ID or final tree alone could hide work in an intermediate commit.
func (e *engineImpl) sameChanges(ctx context.Context, a, b git.RevRange) bool {
	nodes := e.git.ReadCommitNodes(ctx, a, b)
	for _, rr := range []git.RevRange{a, b} {
		commits, err := nodes.Get(rr.String())
		if err != nil || len(commits) == 0 {
			return false
		}
		next := rr.Head
		for _, commit := range commits {
			if commit.SHA != next || len(commit.Parents) != 1 {
				return false
			}
			next = commit.Parents[0]
		}
		if next != rr.Base {
			return false
		}
	}
	changes := func(rr git.RevRange) (string, error) {
		return e.git.RunRaw(ctx, "log", "--raw", "--no-abbrev", "--no-renames", "-z",
			"--format=%an%x00%ae%x00%aI%x00%B", "--end-of-options", rr.String(), "--")
	}
	left, err := changes(a)
	if err != nil || left == "" {
		return false
	}
	right, err := changes(b)
	return err == nil && left == right
}
