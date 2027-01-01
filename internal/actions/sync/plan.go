package sync

import (
	"context"
	"maps"
	"slices"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
)

// DryRunPlan is the read-only snapshot of what a sync WOULD do, built from the
// current (remote-aware) state. It carries enough detail to render a preview
// that mirrors the live run — target revision, deletion reasons, restack
// parents. The JSON contract is a stable, names-only projection (see Result);
// the richer fields exist only to make the human-readable preview as
// informative as the real sync.
type DryRunPlan struct {
	PullBranch        string              // trunk that would be pulled (empty if up to date)
	PullRevision      string              // short remote SHA the trunk would move to
	Clean             []DryRunCleanItem   // branches that would be deleted
	Restack           []DryRunRestackItem // branches that would be restacked
	RestackStacks     []string            // deduped stack roots covering the restack set (JSON only)
	SkippedStacks     []actions.RestackWorktreeHold
	CheckoutHolds     []actions.RestackHeldInfo
	RestackRequested  bool
	AllStacks         bool
	NoRestack         bool
	TrunkStateUnknown bool // trunk's remote relationship could not be resolved
}

// DryRunCleanItem is a branch a sync would delete, with the reason.
type DryRunCleanItem struct {
	Branch string
	Reason string // e.g. "merged into main", "closed on GitHub"
}

// DryRunRestackItem is a branch a sync would restack onto Parent.
type DryRunRestackItem struct {
	Branch string
	Parent string
}

// Result projects the plan onto the stable JSON contract (branch names only).
// The shape is byte-compatible with what scripts already consume, so the richer
// preview fields are deliberately dropped here.
func (p DryRunPlan) Result() DryRunResult {
	result := DryRunResult{
		WouldPull:          p.PullBranch,
		WouldClean:         []string{},
		WouldRestack:       []string{},
		WouldRestackStacks: p.RestackStacks,
		TrunkStateUnknown:  p.TrunkStateUnknown,
	}
	for _, hold := range p.CheckoutHolds {
		result.HeldBranches = append(result.HeldBranches, hold.Branch)
	}
	for _, hold := range p.SkippedStacks {
		result.SkippedStacks = append(result.SkippedStacks, hold.StackRoot)
	}
	for _, c := range p.Clean {
		result.WouldClean = append(result.WouldClean, c.Branch)
	}
	for _, r := range p.Restack {
		result.WouldRestack = append(result.WouldRestack, r.Branch)
	}
	return result
}

// PlanDryRun builds a read-only snapshot of what a sync WOULD do from the
// current (remote-aware) state. It never mutates: it probes remote status and
// reads PR/deletion state, but performs no fetch-and-merge, deletion, restack,
// or GitHub write. It is a query rather than a simulation of Action with a
// special handler; the dirty-worktree skip decision is shared with Action via
// actions.ManagedWorktreeHolds so the preview cannot promise work the run then
// skips.
//
// ctx should be the bounded remote-operation context so every remote-status and
// deletion read shares one deadline.
func PlanDryRun(ctx context.Context, deps Deps, opts Options) (DryRunPlan, error) {
	plan := DryRunPlan{RestackRequested: opts.Restack, AllStacks: opts.AllStacks, NoRestack: opts.NoRestack}
	eng := deps.Engine
	remote := eng.ReadBranchRemoteStatuses(ctx, eng.AllBranches())
	trunk := eng.Trunk()
	remoteStatus := remote.ForBranch(trunk)
	switch {
	case remoteStatus.Unknown():
		// Report the uncertainty rather than the absence of work: the remote
		// SHA is known but its objects are not local, so Behind() is false for
		// want of a merge base, not because trunk is current.
		plan.TrunkStateUnknown = true
	case remoteStatus.Behind():
		plan.PullBranch = trunk.Name()
		plan.PullRevision = git.ShortRevision(remoteStatus.RemoteSha, 0)
	}

	plan.SkippedStacks, _ = actions.ManagedWorktreeHolds(ctx, eng)
	dirty := dirtyAnchorSet{}
	for _, hold := range plan.SkippedStacks {
		dirty[hold.StackRoot] = true
	}
	// Suppress cleanup diagnostics in the machine-readable response.
	deps.Cleanup.Out = output.NewNullOutput()
	deletion, err := planCleanup(ctx, deps, &opts, dirty, remote)
	if err != nil {
		return DryRunPlan{}, err
	}
	cleanup, err := actions.PreviewBranchDeletions(ctx, deps.Cleanup, deletion, automaticDeletions(deletion))
	if err != nil {
		return DryRunPlan{}, err
	}
	plan.CheckoutHolds = cleanup.CheckoutHolds
	for _, name := range slices.Sorted(maps.Keys(cleanup.DeletedBranches)) {
		plan.Clean = append(plan.Clean, DryRunCleanItem{Branch: name, Reason: cleanup.DeletedBranches[name]})
	}
	snapshot := afterCleanup(deletion.Topology, cleanup)
	names := restackCandidates(snapshot, opts, dirty, cleanup)
	// Match the engine's whole-stack hold even when only a descendant
	// was selected. An ownership edge alone cannot reveal a missing base.
	for _, name := range names {
		root := snapshot.StackRoot(name)
		if dirty[root] {
			continue
		}
		if base := snapshot.WorktreeDependency(name); base != "" {
			if _, exists := snapshot.Branch(base); !exists {
				dirty[root] = true
				plan.SkippedStacks = append(plan.SkippedStacks, actions.RestackWorktreeHold{
					Scope: actions.RestackWorktreeHoldStack, Branch: root, StackRoot: root,
					Reason: engine.MissingWorktreeBaseReason(base, root),
				})
			}
		}
	}
	names = slices.DeleteFunc(names, func(name string) bool { return dirty[snapshot.StackRoot(name)] })
	ordered, cycleHolds := actions.OrderRestackSelection(snapshot, engine.BranchesFromNames(eng, names))
	plan.SkippedStacks = append(plan.SkippedStacks, cycleHolds...)
	statuses := eng.ReadBranchStatuses(ctx, ordered)
	roots := map[string]bool{}
	moving := map[string]bool{snapshot.TrunkName(): plan.PullBranch != ""}
	for _, name := range cleanup.BranchesWithNewParents {
		moving[name] = true
	}
	for _, branch := range ordered {
		name := branch.Name()
		b, _ := snapshot.Branch(name)
		if b.LockReason.IsLocked() && b.LockReason != engine.LockReasonDraining {
			continue
		}
		parent := b.Parent
		if b.IsWorktreeAnchor() && b.WorktreeBase != "" {
			parent = b.WorktreeBase
		}
		if !moving[name] && !moving[parent] && statuses.IsUpToDateByName(name) {
			continue
		}
		moving[name] = true
		plan.Restack = append(plan.Restack, DryRunRestackItem{Branch: name, Parent: parent})
		if root := snapshot.StackRoot(name); root != "" {
			roots[root] = true
		}
	}
	plan.RestackStacks = slices.Sorted(maps.Keys(roots))
	return plan, ctx.Err()
}

// afterCleanup projects only topology. A live sync re-reads the engine after
// deletion, since prompts, fetches and checkout races can change the selection.
func afterCleanup(s *engine.StackSnapshot, cleanup *actions.CleanBranchesResult) *engine.StackSnapshot {
	if len(cleanup.DeletedBranches) == 0 {
		return s
	}
	parents := map[string]string{}
	for _, m := range cleanup.Reparented {
		parents[m.Branch] = m.NewParent
	}
	current := s.CurrentBranch()
	var branches []engine.BranchSnapshot
	for _, name := range s.BranchNames() {
		if _, deleted := cleanup.DeletedBranches[name]; deleted {
			if name == current {
				current = s.TrunkName()
			}
			continue
		}
		b, _ := s.Branch(name)
		if parent, ok := parents[name]; ok {
			b.Parent = parent
		}
		branches = append(branches, b)
	}
	return engine.NewStackSnapshot(s.TrunkName(), current, branches, engine.SortStrategyAlphabetical)
}
