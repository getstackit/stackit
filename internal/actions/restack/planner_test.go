package restack_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/restack"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type preflightEngine struct {
	restack.PlanEngine
	mergeBaseErr error
}

func (e preflightEngine) GetMergeBase(context.Context, string, string) (string, error) {
	return "", e.mergeBaseErr
}

func TestPlannerReusesAncestryForUnchangedTips(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	branches := engine.BranchesFromNames(s.Engine, []string{"a", "b", "c"})
	eng := preflightEngine{PlanEngine: s.Engine, mergeBaseErr: errors.New("unexpected merge-base")}
	planner := restack.Planner{Engine: eng, Log: s.Context.Logger}

	plan, err := planner.Plan(t.Context(), branches, nil)
	require.NoError(t, err)
	require.True(t, plan.Empty())
	_, err = planner.Plan(t.Context(), branches, plan.Engine)
	require.NoError(t, err)
}

func TestPlannerRechecksAncestryWhenEitherTipMoves(t *testing.T) {
	t.Parallel()
	for _, moved := range []string{"base", "feature"} {
		t.Run(moved, func(t *testing.T) {
			t.Parallel()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("base", "feature")
			branches := engine.BranchesOf(s.Engine.GetBranch("feature"))
			prePlan, err := s.Engine.PlanRestack(t.Context(), branches)
			require.NoError(t, err)
			require.False(t, prePlan.HasWork())

			s.Checkout(moved).CommitChange("advanced.txt", "move tip")
			eng := preflightEngine{PlanEngine: s.Engine, mergeBaseErr: errors.New("unrelated histories")}
			planner := restack.Planner{Engine: eng, Log: s.Context.Logger}
			_, err = planner.Plan(t.Context(), branches, prePlan)
			require.ErrorIs(t, err, eng.mergeBaseErr)
			require.ErrorContains(t, err, "branch feature and parent base have no common ancestor")
		})
	}
}
