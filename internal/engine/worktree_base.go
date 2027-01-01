package engine

import (
	"context"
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

// PrepareAnchorRestore saves the exact refs DeleteBranch removes. In particular,
// --from may have advanced or disappeared, so recreating an anchor from the
// source's current tip would lose its recorded divergence point.
func (e *engineImpl) PrepareAnchorRestore(ctx context.Context, name string) (func(context.Context) error, error) {
	head := git.BranchRefName(name)
	refs := e.git.ReadRevisions(ctx, head, git.MetadataRefName(name), git.LocalMetadataRefName(name))
	if _, err := refs.Get(head); err != nil {
		return nil, err
	}
	var updates []git.RefUpdate
	for ref, sha := range refs.Values() {
		updates = append(updates, git.RefUpdate{RefName: ref, NewSHA: sha, MustNotExist: true})
	}
	return func(ctx context.Context) error {
		if err := e.git.UpdateRefs(ctx, updates, "stackit: restore worktree anchor"); err != nil {
			return fmt.Errorf("failed to restore worktree anchor %s: %w", name, err)
		}
		return e.rebuild(ctx)
	}, nil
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
