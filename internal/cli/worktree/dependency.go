package worktree

import (
	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/app"
)

func renderDependencyTree(ctx *app.Context, result *worktree.ListResult) {
	ctx.Output.Println(ctx.Engine.Trunk().Name())
	children := make(map[string][]worktree.Entry)
	present := make(map[string]bool)
	for _, wt := range result.Worktrees {
		present[wt.Name.String()] = true
	}
	for _, wt := range result.Worktrees {
		parent := ""
		if d := wt.Dependency; d != nil && present[d.Worktree] {
			parent = d.Worktree
		}
		children[parent] = append(children[parent], wt)
	}
	seen := make(map[string]bool)
	var walk func(string, string)
	walk = func(parent, prefix string) {
		for i, wt := range children[parent] {
			if seen[wt.AnchorBranch] {
				continue
			}
			seen[wt.AnchorBranch] = true
			edge, next := "├──", "│   "
			if i == len(children[parent])-1 {
				edge, next = "└──", "    "
			}
			renderWorktreeEntry(ctx, wt, result.CurrentAnchor, prefix+edge)
			walk(wt.Name.String(), prefix+next)
		}
	}
	walk("", "")
	for _, wt := range result.Worktrees {
		if !seen[wt.AnchorBranch] {
			renderWorktreeEntry(ctx, wt, result.CurrentAnchor, "? ")
		}
	}
}
