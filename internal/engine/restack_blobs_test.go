package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type restackBlobRunner struct {
	git.Runner
	batches []int
	onBatch func() error
}

func (g *restackBlobRunner) CreateBlobs(ctx context.Context, contents ...string) ([]string, error) {
	g.batches = append(g.batches, len(contents))
	if len(contents) > 1 && g.onBatch != nil {
		if err := g.onBatch(); err != nil {
			return nil, err
		}
	}
	return g.Runner.CreateBlobs(ctx, contents...)
}

func TestValidatedRestackBatchesBlobsAndChecksRefs(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"batch", "fallback", "branch moved", "metadata moved", "late commit", "late metadata"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
			s.Checkout("main").CommitChange("advanced.txt", "main advances")
			g := &restackBlobRunner{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil)}
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: g})
			require.NoError(t, err)
			branches := engine.BranchesFromNames(eng, []string{"a", "b", "c"})
			plan, err := eng.PlanRestack(ctx, branches)
			require.NoError(t, err)
			validation, err := eng.ValidateRebases(ctx, plan.Specs(), engine.ValidateRebasesOpts{})
			require.NoError(t, err)
			require.True(t, validation.Success)

			refs := []string{"a", "b", "c", git.MetadataRefName("a"), git.MetadataRefName("b"), git.MetadataRefName("c")}
			expected := s.Git.ReadRevisions(ctx, refs...).Values()
			require.Len(t, expected, len(refs))
			// Changes after validation but before the apply snapshot must be
			// preserved just like changes during the transaction below.
			switch mode {
			case "late commit":
				s.Checkout("c").CommitChange("late.txt", "concurrent commit").Checkout("main")
				expected["c"], err = s.Git.ReadRevisions(ctx, "c").One()
				require.NoError(t, err)
			case "late metadata":
				a, b := git.MetadataRefName("a"), git.MetadataRefName("b")
				require.NoError(t, s.Git.UpdateRefs(ctx, []git.RefUpdate{{RefName: a, OldSHA: expected[a], NewSHA: expected[b]}}, "concurrent edit"))
				expected[a] = expected[b]
			}
			g.onBatch = func() error {
				switch mode {
				case "fallback":
					return errors.New("batch failed")
				case "branch moved":
					require.NoError(t, s.Git.UpdateBranchRefCAS(ctx, git.BranchRefUpdate{Branch: "a", ExpectedOld: expected["a"], NewRevision: expected["b"]}))
					expected["a"] = expected["b"]
				case "metadata moved":
					a, b := git.MetadataRefName("a"), git.MetadataRefName("b")
					require.NoError(t, s.Git.UpdateRefs(ctx, []git.RefUpdate{{RefName: a, OldSHA: expected[a], NewSHA: expected[b]}}, "concurrent edit"))
					expected[a] = expected[b]
				}
				return nil
			}

			_, err = eng.RestackBranches(ctx, branches, engine.RestackOpts{Plan: plan, Validation: validation})
			switch mode {
			case "late commit":
				require.ErrorContains(t, err, "branch c changed after rebase validation")
				require.Equal(t, expected, s.Git.ReadRevisions(ctx, refs...).Values())
				require.Empty(t, g.batches)
				return
			case "branch moved", "metadata moved", "late metadata":
				require.ErrorContains(t, err, "failed to update refs atomically")
				require.Equal(t, expected, s.Git.ReadRevisions(ctx, refs...).Values())
				return
			case "fallback":
				require.Equal(t, []int{3, 1, 1, 1}, g.batches)
			default:
				require.Equal(t, []int{3}, g.batches)
			}
			require.NoError(t, err)
			require.Equal(t, validation.NewSHAs, eng.BatchRevisions(ctx, branches))
			revs := eng.BatchRevisions(ctx, engine.BranchesFromNames(eng, []string{"main", "a", "b"}))
			fresh := git.NewMetadataStore(g.Runner)
			for child, parent := range map[string]string{"a": "main", "b": "a", "c": "b"} {
				meta, err := fresh.ReadMetadata(ctx, child).One()
				require.NoError(t, err)
				require.NotNil(t, meta.GetParentBranchRevision())
				require.Equal(t, revs[parent], *meta.GetParentBranchRevision(), child)
			}
		})
	}
}
