package actions

import (
	"context"
	"maps"
	"slices"

	"github.com/getstackit/stackit/internal/engine"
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
		preserve, err := deps.Engine.PrepareWorktreeAnchorCleanup(ctx, anchor, children, selected)
		if err == nil && preserve != nil && apply {
			err = preserve(ctx)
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
