package engine_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestPreparedRestackRejectsInvalidSelectionsBeforeWriting(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a", "b")
	s.Checkout("main").CommitChange("advance.txt", "advance main")
	eng := s.Engine
	a, b := eng.GetBranch("a"), eng.GetBranch("b")
	branches := engine.BranchesOf(a, b)
	plan, err := eng.PlanRestack(ctx, branches)
	require.NoError(t, err)
	prepared, report, err := eng.PrepareRestack(ctx, plan, engine.ValidateRebasesOpts{})
	require.NoError(t, err)
	require.True(t, report.Success)
	refs := []string{"a", "b", git.MetadataRefName("a"), git.MetadataRefName("b")}
	before := s.Git.ReadRevisions(ctx, refs...).Values()
	require.Len(t, before, len(refs))

	other, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main"})
	require.NoError(t, err)
	_, _, err = other.PrepareRestack(ctx, plan, engine.ValidateRebasesOpts{})
	require.ErrorContains(t, err, "does not belong")
	_, err = other.ApplyRestack(ctx, branches, prepared, engine.RestackOpts{})
	require.ErrorContains(t, err, "does not belong")
	_, err = eng.ApplyRestack(ctx, branches, engine.PreparedRestack{}, engine.RestackOpts{})
	require.ErrorContains(t, err, "does not belong")
	for _, selection := range []engine.Branches{{b}, {b, a}, {a, a}, {a, eng.Trunk()}} {
		_, err := eng.ApplyRestack(ctx, selection, prepared, engine.RestackOpts{})
		require.Error(t, err, "selection %v", selection.Names())
		require.Equal(t, before, s.Git.ReadRevisions(ctx, refs...).Values())
	}

	// A diagnostic consumer and a progress callback both edit their own
	// copies. Neither can change the writes that the engine authorized.
	wantA, wantB := report.NewSHAs["a"], report.NewSHAs["b"]
	report.NewSHAs["a"] = before["b"]
	delete(report.NewSHAs, "b")
	*plan = engine.RestackPlan{}
	_, err = eng.ApplyRestack(ctx, branches, prepared, engine.RestackOpts{
		Progress: func(engine.Branch, engine.RestackBranchResult) {
			branches[1] = eng.Trunk()
		},
	})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"a": wantA, "b": wantB}, s.Git.ReadRevisions(ctx, "a", "b").Values())
}

func TestPreparedRestackRejectsMovedParent(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"before validation", "before apply"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a")
			s.Checkout("main").CommitChange("advance.txt", "advance main")
			branches := engine.BranchesOf(s.Engine.GetBranch("a"))
			refs := []string{"a", git.MetadataRefName("a")}
			before := s.Git.ReadRevisions(ctx, refs...).Values()
			plan, err := s.Engine.PlanRestack(ctx, branches)
			require.NoError(t, err)
			if phase == "before validation" {
				s.CommitChange("more.txt", "advance main again")
			}
			prepared, _, err := s.Engine.PrepareRestack(ctx, plan, engine.ValidateRebasesOpts{})
			require.NoError(t, err)
			if phase == "before apply" {
				s.CommitChange("more.txt", "advance main again")
			}
			_, err = s.Engine.ApplyRestack(ctx, branches, prepared, engine.RestackOpts{})
			require.ErrorContains(t, err, "parent main changed")
			require.Equal(t, before, s.Git.ReadRevisions(ctx, refs...).Values())
		})
	}
}
