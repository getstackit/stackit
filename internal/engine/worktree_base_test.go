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
