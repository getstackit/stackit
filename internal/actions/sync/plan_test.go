package sync

import (
	"testing"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"

	"github.com/stretchr/testify/require"
)

// TestDryRunPlanResult locks the JSON contract: the rich preview plan must
// project to a names-only DryRunResult, dropping the display detail (target
// revision, deletion reason, restack parent) that only the text preview uses.
func TestDryRunPlanResult(t *testing.T) {
	t.Parallel()
	plan := DryRunPlan{
		PullBranch:    "main",
		PullRevision:  "abc1234",
		Clean:         []DryRunCleanItem{{Branch: "feat-old", Reason: "merged into main"}},
		Restack:       []DryRunRestackItem{{Branch: "feat-api", Parent: "main"}},
		RestackStacks: []string{"feat-api"},
		SkippedStacks: []actions.RestackWorktreeHold{{StackRoot: "feat-wip", Reason: "uncommitted changes"}},
	}
	result := plan.Result()
	require.Equal(t, "main", result.WouldPull)
	require.Equal(t, []string{"feat-old"}, result.WouldClean)
	require.Equal(t, []string{"feat-api"}, result.WouldRestack)
	require.Equal(t, []string{"feat-api"}, result.WouldRestackStacks)
	require.Equal(t, []string{"feat-wip"}, result.SkippedStacks)
}

func TestRestackCandidatesAfterCleanup(t *testing.T) {
	t.Parallel()
	snapshot := engine.NewStackSnapshot("main", "held", []engine.BranchSnapshot{
		{Name: "main"}, {Name: "merged", Parent: "main"}, {Name: "child", Parent: "merged"},
		{Name: "leaf", Parent: "child"}, {Name: "held", Parent: "main"}, {Name: "blocked", Parent: "held"},
		{Name: "dirty", Parent: "main"}, {Name: "work", Parent: "dirty"}, {Name: "other", Parent: "main"},
	}, engine.SortStrategyAlphabetical)
	cleanup := &actions.CleanBranchesResult{
		DeletedBranches:        map[string]string{"merged": "merged"},
		BranchesWithNewParents: []string{"child"},
		Reparented:             []actions.ReparentedBranch{{Branch: "child", OldParent: "merged", NewParent: "main"}},
		BlockedDeletions:       []string{"held"},
	}
	projected := afterCleanup(snapshot, cleanup)
	require.Equal(t, "merged", snapshot.StackRoot("leaf"))
	require.Equal(t, "child", projected.StackRoot("leaf"))
	scope := func(opts Options) []string {
		return restackCandidates(projected, opts, dirtyAnchorSet{"dirty": true}, cleanup)
	}
	require.Equal(t, []string{"child", "leaf"}, scope(Options{}))
	require.Empty(t, scope(Options{NoRestack: true}))
	require.Equal(t, []string{"child", "leaf"}, scope(Options{Restack: true}))
	require.Equal(t, []string{"child", "other", "leaf"}, scope(Options{Restack: true, AllStacks: true}))
	require.Equal(t, []string{"child", "leaf"}, scope(Options{RestackScope: []string{"blocked", "work", "leaf"}}))
}
