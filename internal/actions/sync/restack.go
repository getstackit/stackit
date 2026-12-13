package sync

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/rerere"
)

// restackCandidates uses the surviving topology for both preview and execution.
// A retained checkout blocks its entire subtree, even under an explicit scope.
func restackCandidates(s *engine.StackSnapshot, opts Options, dirty dirtyAnchorSet, cleanup *actions.CleanBranchesResult) []string {
	if opts.NoRestack {
		return nil
	}
	blocked := map[string]bool{}
	for _, root := range cleanup.BlockedDeletions {
		if !blocked[root] {
			for _, name := range s.Subtree(root) {
				blocked[name] = true
			}
		}
	}
	selected := map[string]int{}
	add := func(name string) {
		b, ok := s.Branch(name)
		if ok && b.Parent != "" && !blocked[name] && !dirty[s.StackRoot(name)] {
			selected[name] = b.Depth
		}
	}
	for _, name := range cleanup.BranchesWithNewParents {
		for _, child := range s.Subtree(name) {
			add(child)
		}
	}
	switch {
	case opts.RestackScope != nil:
		for _, name := range opts.RestackScope {
			add(name)
		}
	case opts.Restack && (opts.AllStacks || s.CurrentBranch() == s.TrunkName()):
		for _, name := range s.Subtree(s.TrunkName()) {
			add(name)
		}
	case opts.Restack:
		current, ok := s.Branch(s.CurrentBranch())
		if ok && current.Parent != "" {
			for _, name := range s.Subtree(current.Name) {
				add(name)
			}
			for parent, exists := s.Branch(current.Parent); exists && parent.Parent != ""; parent, exists = s.Branch(parent.Parent) {
				add(parent.Name)
			}
		}
	}
	return slices.SortedFunc(maps.Keys(selected), func(a, b string) int {
		return cmp.Or(cmp.Compare(selected[a], selected[b]), cmp.Compare(a, b))
	})
}

func restackBranches(ctx context.Context, deps Deps, sortedBranches engine.Branches, handler Handler, summary *Summary) (actions.RestackOutcome, error) {
	if len(sortedBranches) == 0 {
		return actions.RestackOutcome{}, nil
	}

	// Sync opens the restack phase and reports its own summary, so only the
	// per-branch events reach the handler.
	pauser, _ := handler.(rerere.Pauser)
	// Total is every branch handed to restack. Each normally reports exactly
	// one result, but PlanRestack drops a branch whose revision, metadata, or
	// merge base it cannot read, and that branch reports nothing — so the k/N
	// counter can finish short of N rather than overshoot it.
	handler.EmitEvent(Event{Phase: PhaseRestack, Type: EventStarted, Total: len(sortedBranches)})
	restackStart := time.Now()
	outcome, err := actions.RunRestack(ctx, deps.Restack, actions.RestackRequest{
		Branches:       sortedBranches,
		ConflictPolicy: actions.RestackConflictPrompt,
		Prompter:       handler,
		PromptRerere:   deps.Restack.Interactive && !deps.Restack.Quiet && handler.IsInteractive(),
		Pauser:         pauser,
		Activity:       actions.RestackActivity(handler),
	}, actions.RestackBranchFunc(handler.OnRestackBranch))

	summary.BranchesRestacked += outcome.Summary.Restacked
	summary.BranchesReparented += outcome.Summary.Reparented
	summary.BranchesSkipped += len(outcome.Summary.Conflicts)
	summary.ConflictBranches = append(summary.ConflictBranches, outcome.Summary.Conflicts...)
	summary.BranchesBlocked += len(outcome.Summary.Blocked)
	for _, held := range outcome.Summary.Held {
		summary.recordHold(held.Branch, held.Reason)
	}
	deps.Log.Info("restack branches completed durationMs=%d branchCount=%d", time.Since(restackStart).Milliseconds(), len(sortedBranches))

	return outcome, err
}
