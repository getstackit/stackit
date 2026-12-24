package restack_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/restack"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestExecutorHoldsBackConflictedStacks(t *testing.T) {
	t.Parallel()
	// main -> a -> b, and an unrelated stack main -> x.
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a", "b")
	s.Checkout("main").CreateBranch("x").Commit("x change").TrackBranch("x", "main").Checkout("main")

	var got []restack.Progress
	var restacked []string
	exec := restack.Executor{
		Engine: s.Engine,
		Log:    s.Context.Logger,
		Report: func(p restack.Progress) {
			got = append(got, p)
			if p.Result == engine.RestackDone || p.Result == engine.RestackUnneeded {
				restacked = append(restacked, p.Branch)
			}
		},
	}

	a, b, x := s.Engine.GetBranch("a"), s.Engine.GetBranch("b"), s.Engine.GetBranch("x")
	s.CommitChange("trunk.txt", "advance trunk")
	planner := restack.Planner{Engine: s.Engine, Log: s.Context.Logger}
	plan, err := planner.Plan(t.Context(), engine.BranchesOf(a, b, x), nil)
	require.NoError(t, err)
	plan.Apply = engine.BranchesOf(b, x)
	plan.Conflicts = []string{"a"}
	require.NoError(t, exec.Execute(t.Context(), plan, restack.ConflictContinue, nil))

	// b shares a's stack, so a's conflict holds it back; x is independent and
	// still applies.
	require.NotContains(t, restacked, "b")
	require.Contains(t, restacked, "x")
	require.Contains(t, got, restack.Progress{Branch: "a", Result: engine.RestackConflict, Conflict: true})
	require.Contains(t, got, restack.Progress{Branch: "b", Result: engine.RestackBlocked})
}

// cancelingEngine cancels the operation once the executor has detached HEAD
// and is about to start the conflicting rebase.
type cancelingEngine struct {
	restack.ApplyEngine
	cancel context.CancelFunc
}

func (e cancelingEngine) RestackBranches(ctx context.Context, branches engine.Branches, opts engine.RestackOpts) (engine.RestackBatchResult, error) {
	e.cancel()
	return e.ApplyEngine.RestackBranches(ctx, branches, opts)
}

func TestExecutorCanceledConflictWorkflowReturnsToBranch(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a", "b").Checkout("b")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	exec := restack.Executor{
		Engine: cancelingEngine{ApplyEngine: s.Engine, cancel: cancel},
		Log:    s.Context.Logger,
		Report: func(restack.Progress) {},
	}
	plan := &restack.Plan{
		Branches:  engine.BranchesOf(s.Engine.GetBranch("a"), s.Engine.GetBranch("b")),
		Conflicts: []string{"a"},
	}

	require.ErrorIs(t, exec.Execute(ctx, plan, restack.ConflictEnterWorkflow, nil), context.Canceled)

	current := s.Engine.CurrentBranch(t.Context())
	require.NotNil(t, current, "HEAD must not stay detached after a cancel")
	require.Equal(t, "b", current.Name())
}
