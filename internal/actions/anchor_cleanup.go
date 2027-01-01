package actions

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

// protectWorktreeAnchors runs before branch cleanup can remove a linked checkout
// or delete the child that proves a rewritten landing.
func protectWorktreeAnchors(ctx context.Context, deps CleanBranchesDeps, topology *engine.StackSnapshot, selection *resolvedDeletion, apply bool) {
	selected := make(map[string]bool, len(selection.branches))
	candidates := make(map[string]map[string]bool)
	for _, name := range selection.branches {
		selected[name] = true
		root := topology.StackRoot(name)
		if node, ok := topology.Branch(root); ok && node.IsWorktreeAnchor() {
			if candidates[root] == nil {
				candidates[root] = make(map[string]bool)
			}
			candidates[root][name] = true
		}
	}

	for _, anchor := range slices.Sorted(maps.Keys(candidates)) {
		children := candidates[anchor]
		cleanup, err := deps.Engine.PrepareWorktreeAnchorCleanup(ctx, anchor, children, selected)
		if err == nil && cleanup.Preserve != nil && apply {
			err = cleanup.Preserve(ctx)
		}
		if err == nil && cleanup.KeepWorktree {
			err = selection.keepAnchorWorktree(ctx, deps.Engine, anchor, cleanup.Verify)
		}
		if err == nil {
			continue
		}
		for name := range children {
			delete(selected, name)
		}
		if apply {
			deps.Out.Warn("Worktree cleanup: %s", err)
		}
		selection.result.CheckoutHolds = append(selection.result.CheckoutHolds, RestackHeldInfo{Branch: anchor, Reason: err.Error()})
	}
	selection.branches = slices.DeleteFunc(selection.branches, func(name string) bool { return !selected[name] })
	selection.checkouts = slices.DeleteFunc(selection.checkouts, func(checkout linkedCheckout) bool { return !selected[checkout.branch] })
}

func (b *resolvedDeletion) keepAnchorWorktree(ctx context.Context, eng engine.Engine, anchor string, verify map[string]string) error {
	for ref, sha := range verify {
		if prior, exists := b.verify[ref]; exists && prior != sha {
			return fmt.Errorf("ref %s changed during worktree cleanup, retry sync", ref)
		}
	}
	wt, err := eng.OwningWorktree(ctx, eng.GetBranch(anchor))
	if err != nil {
		return err
	}
	if wt != nil {
		for i := range b.checkouts {
			if git.SameWorktreePath(b.checkouts[i].path, wt.Path) {
				b.checkouts[i].keepOn = anchor
			}
		}
		b.retained = append(b.retained, *wt)
	}
	if b.verify == nil {
		b.verify = make(map[string]string)
	}
	maps.Copy(b.verify, verify)
	return nil
}
