package worktree

import (
	"context"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

// Dependency compares the last consumed upstream tip with the live local ref.
type Dependency struct {
	Branch       string `json:"branch"`
	Worktree     string `json:"worktree,omitempty"`
	Base         string `json:"base"`
	Tip          string `json:"tip,omitempty"`
	Status       string `json:"status"`
	Ahead        int    `json:"ahead,omitempty"`
	NeedsRestack bool   `json:"needs_restack"`
}

func inspectDependency(ctx context.Context, eng engine.Engine, graph *engine.StackSnapshot, anchor string, owners map[string]string) *Dependency {
	a, ok := graph.Branch(anchor)
	if !ok || !a.IsWorktreeAnchor() || a.WorktreeBase == "" || a.WorktreeBase == graph.TrunkName() {
		return nil
	}
	base := a.WorktreeBase
	d := &Dependency{Branch: base, Worktree: owners[graph.StackRoot(base)], Base: a.ParentBranchRevision, Status: "unknown", NeedsRestack: true}
	parent, ok := graph.Branch(base)
	if !ok {
		d.Status = "missing"
		return d
	}
	tip, err := eng.GetBranch(base).Revision(ctx)
	if err != nil || d.Base == "" {
		return d
	}
	d.Tip = tip
	landed, err := eng.IsAncestor(ctx, tip, graph.TrunkName())
	if err != nil {
		return d
	}
	if pr := parent.PRInfo(); landed || (pr != nil && pr.State == git.PRStateMerged) {
		d.Status = "landed"
		return d
	}
	if tip == d.Base {
		d.Status = "current"
		d.NeedsRestack = false
		return d
	}
	advanced, err := eng.IsAncestor(ctx, d.Base, tip)
	if err != nil {
		return d
	}
	if !advanced {
		d.Status = "rewritten"
		return d
	}
	d.Status = "advanced"
	if commits, err := eng.GetTrunkCommitsInRange(ctx, git.RevRange{Base: d.Base, Head: tip}); err == nil {
		d.Ahead = len(commits)
	}
	return d
}
