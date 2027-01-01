package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

// PrepareWorktreeAnchorCleanup checks what will protect the anchor after the
// selected child branches disappear. For a verified rewritten landing, return
// the transaction that saves the original anchor before any checkout leaves.
func (e *engineImpl) PrepareWorktreeAnchorCleanup(ctx context.Context, name string, candidates, deleting map[string]bool) (func(context.Context) error, error) {
	head := git.BranchRefName(name)
	tip, err := e.git.ReadRevisions(ctx, head).Get(head)
	if err != nil {
		return nil, err
	}
	meta, err := e.metadata.ReadMetadata(ctx, name).Record(name)
	if err != nil {
		return nil, err
	}
	if meta.Value.GetBranchType() != git.BranchTypeWorktreeAnchor {
		return nil, fmt.Errorf("branch %s is no longer a worktree anchor", name)
	}
	if recorded := meta.Value.GetParentBranchRevision(); recorded != nil && *recorded == tip {
		return nil, nil
	}
	recoveryRef := WorktreeAnchorRecoveryRef(name, tip)
	if rev, err := e.git.ReadRevisions(ctx, recoveryRef).Get(recoveryRef); err == nil && rev == tip {
		return nil, nil
	}
	refs, err := e.git.BranchesContaining(ctx, tip)
	if err != nil {
		return nil, err
	}
	var landedCandidates []git.RefUpdate
	for _, ref := range refs {
		branch := strings.TrimPrefix(ref.RefName, git.BranchRefPrefix)
		if branch == name || e.IsWorktreeAnchor(e.GetBranch(branch)) {
			continue
		}
		if !deleting[branch] {
			return nil, nil
		}
		if candidates[branch] {
			landedCandidates = append(landedCandidates, ref)
		}
	}
	trunk := git.BranchRefName(e.Trunk().Name())
	trunkTip, err := e.git.ReadRevisions(ctx, trunk).Get(trunk)
	if err != nil {
		return nil, err
	}
	cache := git.NewSquashMergeCache()
	for _, child := range landedCandidates {
		// Use the pinned Git objects, not the PR status. A merged PR can
		// refer to an older version of this branch.
		landed, err := e.git.IsMerged(ctx, child.OldSHA, trunkTip)
		if err != nil {
			return nil, err
		}
		if !landed {
			landed, err = e.git.IsSquashMerged(ctx, child.OldSHA, trunkTip, cache)
			if err != nil {
				return nil, err
			}
		}
		if landed {
			updates := []git.RefUpdate{
				{RefName: recoveryRef, NewSHA: tip, MustNotExist: true},
				{RefName: head, OldSHA: tip, VerifyOnly: true},
				{RefName: git.MetadataRefName(name), OldSHA: meta.SHA, VerifyOnly: true},
				{RefName: trunk, OldSHA: trunkTip, VerifyOnly: true},
				child,
			}
			return func(ctx context.Context) error {
				return e.git.UpdateRefs(ctx, updates, "stackit: preserve landed worktree anchor")
			}, nil
		}
	}
	return nil, worktreeAnchorNeedsBranch(name, tip)
}
