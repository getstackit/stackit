package engine

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

// WorktreeAnchorCleanup describes the protection needed before selected children disappear.
type WorktreeAnchorCleanup struct {
	Preserve     func(context.Context) error
	KeepWorktree bool
	Verify       map[string]string
}

// PrepareWorktreeAnchorCleanup checks what will protect the anchor after the
// selected child branches disappear. A verified landing can either permit a
// durable archive of the anchor or leave unrelated local work on the anchor.
func (e *engineImpl) PrepareWorktreeAnchorCleanup(ctx context.Context, name string, candidates, deleting map[string]bool) (WorktreeAnchorCleanup, error) {
	var cleanup WorktreeAnchorCleanup
	head := git.BranchRefName(name)
	tip, err := e.git.ReadRevisions(ctx, head).Get(head)
	if err != nil {
		return cleanup, err
	}
	meta, err := e.metadata.ReadMetadata(ctx, name).Record(name)
	if err != nil {
		return cleanup, err
	}
	if meta.Value.GetBranchType() != git.BranchTypeWorktreeAnchor {
		return cleanup, fmt.Errorf("branch %s is no longer a worktree anchor", name)
	}
	if recorded := meta.Value.GetParentBranchRevision(); recorded != nil && *recorded == tip {
		return cleanup, nil
	}
	recoveryRef := WorktreeAnchorRecoveryRef(name, tip)
	recovery, err := e.git.ListRefs(ctx, recoveryRef)
	if err != nil {
		return cleanup, err
	}
	if recovery[recoveryRef] == tip {
		return cleanup, nil
	}
	refs, err := e.git.BranchesContaining(ctx, tip)
	if err != nil {
		return cleanup, err
	}
	var landedCandidates []git.RefUpdate
	for _, ref := range refs {
		branch := strings.TrimPrefix(ref.RefName, git.BranchRefPrefix)
		if branch == name || e.IsWorktreeAnchor(e.GetBranch(branch)) {
			continue
		}
		if !deleting[branch] {
			return cleanup, nil
		}
		if candidates[branch] {
			landedCandidates = append(landedCandidates, ref)
		}
	}
	trunk := git.BranchRefName(e.Trunk().Name())
	trunkTip, err := e.git.ReadRevisions(ctx, trunk).Get(trunk)
	if err != nil {
		return cleanup, err
	}
	cache := git.NewSquashMergeCache()
	if len(landedCandidates) == 0 {
		verify := map[string]string{head: tip, git.MetadataRefName(name): meta.SHA, trunk: trunkTip}
		for _, branch := range slices.Sorted(maps.Keys(candidates)) {
			ref := git.BranchRefName(branch)
			childTip, err := e.git.ReadRevisions(ctx, ref).Get(ref)
			if err != nil {
				return cleanup, err
			}
			containsAnchor, err := e.git.IsAncestor(ctx, tip, childTip)
			if err != nil {
				return cleanup, err
			}
			if containsAnchor {
				return cleanup, fmt.Errorf("branch %s changed during worktree cleanup, retry sync", branch)
			}
			landed, err := e.anchorChildLanded(ctx, childTip, trunkTip, cache)
			if err != nil {
				return cleanup, err
			}
			if !landed {
				return cleanup, worktreeAnchorNeedsBranch(name, tip)
			}
			verify[ref] = childTip
		}
		return WorktreeAnchorCleanup{KeepWorktree: true, Verify: verify}, nil
	}
	for _, child := range landedCandidates {
		landed, err := e.anchorChildLanded(ctx, child.OldSHA, trunkTip, cache)
		if err != nil {
			return cleanup, err
		}
		if landed {
			updates := []git.RefUpdate{
				{RefName: recoveryRef, NewSHA: tip, MustNotExist: true},
				{RefName: head, OldSHA: tip, VerifyOnly: true},
				{RefName: git.MetadataRefName(name), OldSHA: meta.SHA, VerifyOnly: true},
				{RefName: trunk, OldSHA: trunkTip, VerifyOnly: true},
				child,
			}
			cleanup.Preserve = func(ctx context.Context) error {
				return e.git.UpdateRefs(ctx, updates, "stackit: preserve landed worktree anchor")
			}
			return cleanup, nil
		}
	}
	return cleanup, worktreeAnchorNeedsBranch(name, tip)
}

// A merged PR can refer to an older branch tip, so verify the pinned Git objects.
func (e *engineImpl) anchorChildLanded(ctx context.Context, child, trunk string, cache *git.SquashMergeCache) (bool, error) {
	landed, err := e.git.IsMerged(ctx, child, trunk)
	if err != nil || landed {
		return landed, err
	}
	return e.git.IsSquashMerged(ctx, child, trunk, cache)
}
