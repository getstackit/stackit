package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

// SetWorktreeBase links a new anchor to a tracked branch. Keep this edge
// separate from Parent: a parent's upstack traversals must never reach the
// branches owned by another checkout, even in a linear repository.
func (e *engineImpl) SetWorktreeBase(ctx context.Context, anchor, source string) error {
	topology := e.StackSnapshot(ctx, SortStrategyAlphabetical)
	a, ok := topology.Branch(anchor)
	if !ok || !a.IsWorktreeAnchor() || a.WorktreeBase != "" || len(topology.Children(anchor)) > 0 {
		return fmt.Errorf("expected a new worktree anchor, got %s", anchor)
	}
	if err := topology.validateWorktreeBase(anchor, source); err != nil {
		return err
	}
	rev, err := e.GetBranch(anchor).Revision(ctx)
	if err != nil {
		return err
	}
	tip, err := e.GetBranch(source).Revision(ctx)
	if err != nil || tip != rev {
		return fmt.Errorf("base %s changed during worktree creation", source)
	}
	return e.withMetadataTx(ctx, "record worktree base", func(tx *MetadataTx) error {
		meta, err := tx.ReadMetadata(ctx, anchor).One()
		if err != nil {
			return err
		}
		if meta.GetBranchType() != git.BranchTypeWorktreeAnchor || meta.GetWorktreeBase() != "" {
			return fmt.Errorf("anchor %s changed during worktree creation", anchor)
		}
		return tx.UpdateMeta(anchor, meta.WithWorktreeBase(source).WithParentBranchRevision(&rev))
	})
}

func (s *StackSnapshot) validateWorktreeBase(anchor, source string) error {
	seen := map[string]bool{anchor: true}
	for source != "" && source != s.trunk {
		b, ok := s.Branch(source)
		root := s.StackRoot(source)
		if !ok || b.IsWorktreeAnchor() || root == "" {
			return fmt.Errorf("expected a tracked branch as worktree base, got %s", source)
		}
		if seen[root] {
			return fmt.Errorf("worktree dependency cycle through %s", source)
		}
		seen[root] = true
		parent, _ := s.Branch(root)
		source = parent.WorktreeBase
	}
	return nil
}

// WorktreeDependents returns anchors that still need this branch as a base.
func (s *StackSnapshot) WorktreeDependents(branch string) BranchNames {
	var anchors BranchNames
	for _, name := range s.names {
		if b := s.nodes[name]; b.IsWorktreeAnchor() && b.WorktreeBase == branch {
			anchors = append(anchors, name)
		}
	}
	return anchors
}

// CheckWorktreeBaseRemoval protects dependencies outside the ownership graph.
// Run this before a rewrite moves any refs or changes the checkout.
func (s *StackSnapshot) CheckWorktreeBaseRemoval(branch string) error {
	if anchors := s.WorktreeDependents(branch); len(anchors) > 0 {
		return fmt.Errorf("cannot remove %s: worktree anchors %v depend on it", branch, anchors)
	}
	return nil
}

// worktreeDetachBoundary keeps the inherited source outside the replay
// range while including commits made directly on the anchor.
func (e *engineImpl) worktreeDetachBoundary(ctx context.Context, branch, anchor, target string) (string, error) {
	metadata := e.metadata.ReadMetadata(ctx, branch, anchor)
	child, err := metadata.Get(branch)
	if err != nil {
		return "", err
	}
	marker, err := metadata.Get(anchor)
	if err != nil {
		return "", err
	}
	if child.GetParentBranchName() == nil || *child.GetParentBranchName() != anchor ||
		marker.GetBranchType() != git.BranchTypeWorktreeAnchor {
		return "", fmt.Errorf("branch %s is no longer a child of worktree anchor %s", branch, anchor)
	}
	recorded := getStringValue(child.GetParentBranchRevision())
	if recorded != "" && child.GetLandedParentRevision() == recorded {
		valid, err := e.git.IsAncestor(ctx, recorded, branch)
		if err != nil || !valid {
			recorded = ""
		}
	}
	return e.anchorUpstream(ctx, branch, target, child, marker, recorded, false)
}

// WorktreeAnchorDeletion holds the exact refs checked before worktree removal.
type WorktreeAnchorDeletion struct {
	Delete  func(context.Context) error
	Restore func(context.Context) error
}

// PrepareWorktreeAnchorDeletion protects commits made directly on a hidden
// anchor. A recorded upstream tip is an inherited marker, even after the
// upstream is rewritten. Otherwise a surviving branch must contain the tip.
func (e *engineImpl) PrepareWorktreeAnchorDeletion(ctx context.Context, name string) (*WorktreeAnchorDeletion, error) {
	if name == e.trunk {
		return nil, errors.New("cannot delete trunk branch")
	}
	head := git.BranchRefName(name)
	tip, err := e.git.ReadRevisions(ctx, head).Get(head)
	if err != nil {
		return nil, err
	}
	shared, err := e.metadata.ReadMetadata(ctx, name).Record(name)
	if err != nil {
		return nil, err
	}
	if shared.Value.GetBranchType() != git.BranchTypeWorktreeAnchor {
		return nil, fmt.Errorf("branch %s is not a worktree anchor", name)
	}
	local, err := e.metadata.ReadLocalMetadata(ctx, name).Record(name)
	if err != nil {
		return nil, err
	}

	refs := map[string]string{
		head:                           tip,
		git.MetadataRefName(name):      shared.SHA,
		git.LocalMetadataRefName(name): local.SHA,
	}
	var deletions, restore []git.RefUpdate
	for ref, sha := range refs {
		if sha == "" {
			deletions = append(deletions, git.RefUpdate{RefName: ref, VerifyOnly: true})
			continue
		}
		deletions = append(deletions, git.RefUpdate{RefName: ref, OldSHA: sha, IsDelete: true})
		restore = append(restore, git.RefUpdate{RefName: ref, NewSHA: sha, MustNotExist: true})
	}
	if recorded := shared.Value.GetParentBranchRevision(); recorded == nil || *recorded != tip {
		protection, err := e.findWorktreeAnchorProtection(ctx, name, tip)
		if err != nil {
			return nil, err
		}
		deletions = append(deletions, protection)
	}

	return &WorktreeAnchorDeletion{
		Delete: func(ctx context.Context) error {
			graph := e.StackSnapshot(ctx, SortStrategyAlphabetical)
			if len(graph.Children(name)) > 0 {
				return fmt.Errorf("worktree anchor %s still has stacked branches", name)
			}
			if err := graph.CheckWorktreeBaseRemoval(name); err != nil {
				return err
			}
			if err := e.git.DeleteRefsWithChecks(ctx, deletions); err != nil {
				return fmt.Errorf("failed to delete anchor branch %s: %w", name, err)
			}
			return e.rebuild(ctx)
		},
		Restore: func(ctx context.Context) error {
			if err := e.git.UpdateRefs(ctx, restore, "stackit: restore worktree anchor"); err != nil {
				return fmt.Errorf("failed to restore worktree anchor %s: %w", name, err)
			}
			return e.rebuild(ctx)
		},
	}, nil
}

// WorktreeAnchorRecoveryRef names the exact local commit saved before retiring
// a worktree whose child was landed under different commit IDs.
func WorktreeAnchorRecoveryRef(name, tip string) string {
	return "refs/stackit/retired-anchors/" + tip + "/" + name
}

func (e *engineImpl) findWorktreeAnchorProtection(ctx context.Context, name, tip string) (git.RefUpdate, error) {
	ref := WorktreeAnchorRecoveryRef(name, tip)
	recovery, err := e.git.ListRefs(ctx, ref)
	if err != nil {
		return git.RefUpdate{}, err
	}
	if recovery[ref] == tip {
		return git.RefUpdate{RefName: ref, OldSHA: tip, VerifyOnly: true}, nil
	}
	refs, err := e.git.BranchesContaining(ctx, tip)
	if err != nil {
		return git.RefUpdate{}, err
	}
	for _, ref := range refs {
		branch := strings.TrimPrefix(ref.RefName, git.BranchRefPrefix)
		if branch != name && !e.IsWorktreeAnchor(e.GetBranch(branch)) {
			return ref, nil
		}
	}
	return git.RefUpdate{}, worktreeAnchorNeedsBranch(name, tip)
}

// UnprotectedWorktreeAnchorError means the anchor holds commits that would lose
// their last durable ref if the anchor were deleted.
type UnprotectedWorktreeAnchorError struct {
	name string
	tip  string
}

func (e *UnprotectedWorktreeAnchorError) Error() string {
	return fmt.Sprintf("worktree anchor %s has commits that need a branch to preserve them; run 'git branch <name> %s' first", e.name, e.tip)
}

func worktreeAnchorNeedsBranch(name, tip string) error {
	return &UnprotectedWorktreeAnchorError{name: name, tip: tip}
}

// WorktreeDependency returns the source branch a stack must wait for
// before its bottom PR can target trunk.
func (s *StackSnapshot) WorktreeDependency(name string) string {
	root, ok := s.Branch(s.StackRoot(name))
	if !ok || !root.IsWorktreeAnchor() || root.WorktreeBase == s.trunk {
		return ""
	}
	return root.WorktreeBase
}

// MissingWorktreeBaseReason offers the last consumed tip as a fallback.
// The missing source may have had newer commits, so prefer its actual tip.
func MissingWorktreeBaseReason(base, anchor string) string {
	quote := func(name string) string { return "'" + strings.ReplaceAll(name, "'", "'\\''") + "'" }
	return fmt.Sprintf("missing worktree base %s for %s. Restore its latest tip or recreate the last consumed version with git branch -- %s %s", base, anchor, quote(base), quote(anchor))
}
