package sync

import (
	"context"
	"maps"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestCleanBranchesNonInteractiveRespectsDirtyStackFilter(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"branch1": "main",
		})

	// Mark branch as deletable.
	s.Checkout("main").RunGit("merge", "branch1")
	err := s.Engine.Rebuild(t.Context(), "main")
	require.NoError(t, err)
	err = s.Engine.UpsertPrInfo(t.Context(), s.Engine.GetBranch("branch1"), testhelpers.NewTestPrInfoMerged(1, "main"))
	require.NoError(t, err)

	// Non-interactive path uses NullHandler. Dirty stack filter should prevent deletion.
	result, err := cleanBranches(
		s.Context.Context,
		DepsFrom(s.Context),
		&Options{Force: true},
		map[string]bool{"branch1": true},
		nil,
		&NullHandler{},
		&Summary{},
	)
	require.NoError(t, err)
	require.Empty(t, result.DeletedBranches)
	require.True(t, s.Engine.GetBranch("branch1").IsTracked())
}

type interactiveDeleteTestHandler struct {
	NullHandler
	promptedBranches map[string]string
	promptedUnpushed map[string]bool
}

func (h *interactiveDeleteTestHandler) IsInteractive() bool { return true }

func (h *interactiveDeleteTestHandler) PromptBranchDeletions(branches map[string]string, unpushedBranches map[string]bool) (map[string]bool, error) {
	h.promptedBranches = make(map[string]string, len(branches))
	maps.Copy(h.promptedBranches, branches)
	h.promptedUnpushed = make(map[string]bool, len(unpushedBranches))
	maps.Copy(h.promptedUnpushed, unpushedBranches)
	// Simulate user choosing not to delete any prompted branches.
	return map[string]bool{}, nil
}

func TestCleanBranchesInteractiveDoesNotAutoDeleteUnpushedUtilityBranch(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"util-branch": "main",
		})

	// Set up remote and push trunk + branch so ahead/diverged status can be computed.
	_, err := s.Scene.Repo.CreateBareRemote("origin")
	require.NoError(t, err)
	err = s.Scene.Repo.PushBranch("origin", "main")
	require.NoError(t, err)
	err = s.Scene.Repo.PushBranch("origin", "util-branch")
	require.NoError(t, err)

	// Add an unpushed local commit.
	s.Checkout("util-branch").
		CommitChange("unpushed.txt", "local-only commit")

	// Mark branch as utility and deletable (merged PR).
	err = s.Engine.SetBranchType(t.Context(), s.Engine.GetBranch("util-branch"), git.BranchTypeUtility)
	require.NoError(t, err)
	err = s.Engine.UpsertPrInfo(t.Context(), s.Engine.GetBranch("util-branch"), testhelpers.NewTestPrInfoMerged(1, "main"))
	require.NoError(t, err)

	s.Checkout("main")

	handler := &interactiveDeleteTestHandler{}
	result, err := cleanBranches(
		s.Context.Context,
		DepsFrom(s.Context),
		&Options{Force: true},
		nil,
		nil,
		handler,
		&Summary{},
	)
	require.NoError(t, err)
	require.Empty(t, result.DeletedBranches)
	require.Contains(t, handler.promptedBranches, "util-branch")
	require.True(t, handler.promptedUnpushed["util-branch"])
	require.True(t, s.Engine.GetBranch("util-branch").IsTracked())
}

type cleanupReads struct {
	engine.Engine
	snapshots, graphs, walks int
}

func (e *cleanupReads) StackSnapshot(ctx context.Context, strategy engine.SortStrategy) *engine.StackSnapshot {
	e.snapshots++
	return e.Engine.StackSnapshot(ctx, strategy)
}

func (e *cleanupReads) Graph(ctx context.Context, strategy engine.SortStrategy) *engine.StackGraph {
	e.graphs++
	return e.Engine.Graph(ctx, strategy)
}

func (e *cleanupReads) GetStackRootForBranch(branch engine.Branch) string {
	e.walks++
	return e.Engine.GetStackRootForBranch(branch)
}

func TestCleanupSnapshotLifetime(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithStack(map[string]string{
		"a": "main", "b": "a", "child": "b", "sibling": "b", "other": "main",
	})
	s.Checkout("main").RunGit("merge", "b").Rebuild()
	eng := &cleanupReads{Engine: s.Engine}
	deps := DepsFrom(s.Context)
	deps.Engine, deps.Cleanup.Engine = eng, eng
	for i, name := range []string{"a", "b"} {
		require.NoError(t, eng.UpsertPrInfo(ctx, eng.GetBranch(name), testhelpers.NewTestPrInfoMerged(git.PRNumber(i+1), "main")))
	}
	options := Options{Force: true}
	preview, err := PlanDryRun(ctx, deps, options)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"a", "b"}, preview.Result().WouldClean)
	require.ElementsMatch(t, []string{"child", "sibling"}, preview.Result().WouldRestack)
	require.Equal(t, 1, eng.snapshots)
	require.Zero(t, eng.graphs)

	dirty, err := planCleanup(ctx, deps, &options, dirtyAnchorSet{"a": true}, nil)
	require.NoError(t, err)
	require.Empty(t, dirty.BranchesToDelete)
	require.Zero(t, eng.walks)

	plan, err := planCleanup(ctx, deps, &options, nil, nil)
	require.NoError(t, err)
	// A child moved while the user was confirming the deletion. Only its
	// sibling should still be reparented by execution.
	require.NoError(t, eng.SetParent(ctx, eng.GetBranch("child"), eng.GetBranch("other"), engine.DivergenceRecompute))
	result, err := actions.ExecuteBranchDeletions(ctx, deps.Cleanup, plan, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"sibling"}, result.BranchesWithNewParents)
	require.Equal(t, "other", eng.GetBranch("child").ParentOrTrunk())
	require.Equal(t, "main", eng.GetBranch("sibling").ParentOrTrunk())
}
