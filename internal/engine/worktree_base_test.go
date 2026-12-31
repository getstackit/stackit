package engine_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestWorktreeBaseIsNotAnOwnershipEdge(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.WithInitialCommit()
	ctx := t.Context()
	s.CreateBranch("api").Commit("first").TrackBranch("api", "main")
	s.CreateBranch("anchor").TrackBranch("anchor", "main")
	eng := s.Engine
	require.NoError(t, eng.SetBranchType(ctx, eng.GetBranch("anchor"), git.BranchTypeWorktreeAnchor))
	require.NoError(t, eng.SetWorktreeBase(ctx, "anchor", "api"))
	s.CreateBranch("frontend").Commit("second").TrackBranch("frontend", "anchor")
	require.NoError(t, s.Engine.RenameBranch(ctx, s.Engine.GetBranch("api"), s.Engine.GetBranch("server")))
	snap := s.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	require.Equal(t, "server", snap.PRBase("frontend"))
	require.Equal(t, "anchor", snap.StackRoot("frontend"))
	require.Empty(t, snap.Children("server"))
	a, _ := snap.Branch("anchor")
	rev, err := s.Engine.GetBranch("server").Revision(ctx)
	require.NoError(t, err)
	require.Equal(t, rev, a.ParentBranchRevision)
}

func TestDirectRestackHoldsMissingWorktreeBase(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.WithInitialCommit().CreateBranch("api").Commit("api").TrackBranch("api", "main")
	s.CreateBranch("anchor").TrackBranch("anchor", "main")
	require.NoError(t, s.Engine.SetBranchType(ctx, s.Engine.GetBranch("anchor"), git.BranchTypeWorktreeAnchor))
	require.NoError(t, s.Engine.SetWorktreeBase(ctx, "anchor", "api"))
	s.CreateBranch("ui").Commit("ui").TrackBranch("ui", "anchor")
	s.RunGit("branch", "-D", "api").Rebuild()

	branches := engine.BranchesFromNames(s.Engine, []string{"anchor", "ui"})
	result, err := s.Engine.RestackBranches(ctx, branches, engine.RestackOpts{})
	require.NoError(t, err)
	for _, branch := range branches {
		require.Contains(t, result.Results[branch.Name()].HeldBy, "missing worktree base api")
	}
	require.Equal(t, "api", s.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical).PRBase("ui"))
}
