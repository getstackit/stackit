package engine_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type planningReadsGit struct {
	git.Runner
	ancestryBatches    []int
	individualAncestry int
	landingChecks      map[string]int
	squashChecks       []string
	omitAncestry       bool
}

func (g *planningReadsGit) ReadAncestry(ctx context.Context, ranges ...git.RevRange) git.ReadResults[bool] {
	g.ancestryBatches = append(g.ancestryBatches, len(ranges))
	if g.omitAncestry {
		return git.ReadResults[bool]{}
	}
	return g.Runner.ReadAncestry(ctx, ranges...)
}

func (g *planningReadsGit) IsAncestor(ctx context.Context, base, head string) (bool, error) {
	g.individualAncestry++
	return g.Runner.IsAncestor(ctx, base, head)
}

func (g *planningReadsGit) IsMerged(ctx context.Context, branch, target string) (bool, error) {
	g.landingChecks[branch+":"+target]++
	return g.Runner.IsMerged(ctx, branch, target)
}

func (g *planningReadsGit) IsSquashMerged(ctx context.Context, branch, target string, cache *git.SquashMergeCache) (bool, error) {
	g.squashChecks = append(g.squashChecks, branch+":"+target)
	return g.Runner.IsSquashMerged(ctx, branch, target, cache)
}

func TestRestackPlanningSharesReadsOnlyWithinPlan(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.WithLinearStack3()
	g := &planningReadsGit{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil), landingChecks: make(map[string]int)}
	eng, err := engine.NewEngine(t.Context(), engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: g})
	require.NoError(t, err)
	branches := engine.BranchesFromNames(eng, []string{"a", "b", "c"})
	plan, err := eng.PlanRestack(t.Context(), branches)
	require.NoError(t, err)
	require.False(t, plan.HasWork())
	require.Equal(t, []int{3}, g.ancestryBatches)
	require.Zero(t, g.individualAncestry)
	require.Equal(t, 1, g.landingChecks["a:main"], "the root is also checked as b's parent")

	// A new planning operation must observe refs changed since the first plan.
	s.Checkout("a").CommitChange("advanced.txt", "new root commit")
	plan, err = eng.PlanRestack(t.Context(), branches)
	require.NoError(t, err)
	require.True(t, plan.HasWork())
	require.Equal(t, []int{3, 3}, g.ancestryBatches)
	require.Equal(t, 2, g.landingChecks["a:main"])
}

func TestRestackPlanSkipsSquashOnlyWithCurrentTrunkAncestry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("feature")
	s.Checkout("feature").CommitChange("second.txt", "second commit")
	g := &planningReadsGit{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil), landingChecks: make(map[string]int)}
	eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: g})
	require.NoError(t, err)
	branches := engine.BranchesOf(eng.GetBranch("feature"))
	plan, err := eng.PlanRestack(ctx, branches)
	require.NoError(t, err)
	require.False(t, plan.HasWork())
	require.Equal(t, 1, g.landingChecks["feature:main"])
	require.Empty(t, g.squashChecks)

	g.omitAncestry = true
	plan, err = eng.PlanRestack(ctx, branches)
	require.NoError(t, err)
	require.False(t, plan.HasWork())
	require.Equal(t, []string{"feature:main"}, g.squashChecks)
	g.omitAncestry = false

	// The recorded base is still an ancestor, but main has advanced
	// through a squash of both commits. Only the aggregate scan detects it.
	s.Checkout("main")
	s.RunGit("merge", "--squash", "feature")
	s.RunGit("commit", "-m", "squash feature")
	g.squashChecks = nil
	plan, err = eng.PlanRestack(ctx, branches)
	require.NoError(t, err)
	require.Equal(t, []string{"feature:main"}, g.squashChecks)
	require.False(t, plan.HasWork())
}

func TestRestackPlanInspectionsAreIndependent(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("feature")
	s.Checkout("main").CommitChange("advance.txt", "advance main")
	plan, err := s.Engine.PlanRestack(t.Context(), engine.BranchesOf(s.Engine.GetBranch("feature")))
	require.NoError(t, err)
	specs := plan.Specs()
	require.Len(t, specs, 1)
	specs[0].NewParent = "other"
	delete(plan.Items(), "feature")
	require.True(t, plan.HasWork())
	require.Equal(t, "main", plan.Items()["feature"].NewParent)
	require.Equal(t, "main", plan.Specs()[0].NewParent)
}
