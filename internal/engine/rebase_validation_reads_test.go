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

type validationReadsGit struct {
	git.Runner
	commitBatches []int
	diffBatches   [][]git.RevRange
}

func (g *validationReadsGit) ReadCommitRanges(ctx context.Context, ranges ...git.RevRange) git.ReadResults[[]git.CommitMetadata] {
	g.commitBatches = append(g.commitBatches, len(ranges))
	return g.Runner.ReadCommitRanges(ctx, ranges...)
}

func (g *validationReadsGit) ReadDiffs(ctx context.Context, mode git.DiffReadMode, ranges ...git.RevRange) git.ReadResults[git.DiffSummary] {
	g.diffBatches = append(g.diffBatches, ranges)
	return g.Runner.ReadDiffs(ctx, mode, ranges...)
}

func TestValidationBatchesOriginalRangesAcrossLevels(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	s.Checkout("main").CommitChange("advanced.txt", "main advances")
	g := &validationReadsGit{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil)}
	eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: g})
	require.NoError(t, err)
	branches := engine.BranchesFromNames(eng, []string{"a", "b", "c"})
	plan, err := eng.PlanRestack(ctx, branches)
	require.NoError(t, err)
	require.Len(t, plan.Specs(), 3)
	tips := eng.BatchRevisions(ctx, branches)

	result, err := eng.ValidateRebases(ctx, plan.Specs(), engine.ValidateRebasesOpts{})
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Equal(t, []int{3}, g.commitBatches)
	require.Len(t, g.diffBatches, 4)
	require.Len(t, g.diffBatches[0], 3)
	for i, spec := range plan.Specs() {
		require.Equal(t, git.RevRange{Base: spec.OldUpstream, Head: tips[spec.Branch]}, g.diffBatches[0][i])
		parent := spec.NewParent
		if i > 0 {
			parent = result.NewSHAs[parent]
		}
		require.Equal(t, []git.RevRange{{Base: spec.OldUpstream, Head: parent}}, g.diffBatches[i+1])
	}
	require.Equal(t, tips, eng.BatchRevisions(ctx, branches))
	for child, parent := range map[string]string{"c": "b", "b": "a"} {
		base, err := s.Git.ReadRevisions(ctx, result.NewSHAs[child]+"^").One()
		require.NoError(t, err)
		require.Equal(t, result.NewSHAs[parent], base)
	}

	// Move the last branch after the batch read, before its turn to replay.
	var moveErr error
	result, err = eng.ValidateRebases(ctx, plan.Specs(), engine.ValidateRebasesOpts{Progress: func(event engine.RebaseProgress) {
		if event.Branch == "a" && event.Finished {
			moveErr = s.Git.UpdateBranchRefCAS(ctx, git.BranchRefUpdate{Branch: "c", ExpectedOld: tips["c"], NewRevision: tips["b"]})
		}
	}})
	require.NoError(t, moveErr)
	require.ErrorContains(t, err, "branch c changed during rebase validation")
	require.Nil(t, result)
	require.Equal(t, tips["b"], eng.BatchRevisions(ctx, branches)["c"])
}
