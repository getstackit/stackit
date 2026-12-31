package engine_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

// Exercise all four initial ref combinations in Metadata.tla. Each pair
// names the presence of the shared and local ref respectively.
func TestMetadataPairRetry(t *testing.T) {
	t.Parallel()
	for _, initial := range []string{"00", "01", "10", "11"} {
		for _, writer := range []metadataTier{sharedTier, localTier} {
			for _, when := range []string{"between", "before", "after"} {
				if when == "between" && writer == localTier {
					continue // the local tier hasn't been read yet
				}
				t.Run(initial+"/"+writer.String()+"/"+when, func(t *testing.T) {
					t.Parallel()
					checkMetadataPair(t, initial, writer, when)
				})
			}
		}
	}
}

func checkMetadataPair(t *testing.T, initial string, writer metadataTier, when string) {
	t.Helper()
	ctx := t.Context()
	scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
	r := git.NewRunnerWithPath(scene.Dir, nil)
	e := newTxEngine(t, r, scene.Dir)
	for _, tier := range []metadataTier{sharedTier, localTier} {
		if initial[tier] == '1' {
			require.NoError(t, writeTier(ctx, e.Metadata(), tier, 1))
		}
	}
	other := git.NewMetadataStore(git.NewRunnerWithPath(scene.Dir, nil))
	interrupt := func(at string) {
		if when == at {
			require.NoError(t, writeTier(ctx, other, writer, 2))
		}
	}
	refs := func() string {
		out, err := r.Run(ctx, "for-each-ref", "--format=%(refname) %(objectname)", git.MetadataRefName(tierBranch), git.LocalMetadataRefName(tierBranch))
		require.NoError(t, err)
		return out
	}

	tx := e.BeginTx("mixed write")
	shared, err := tx.ReadMetadata(ctx, tierBranch).One()
	require.NoError(t, err)
	interrupt("between")
	local, err := tx.ReadLocalMetadata(ctx, tierBranch).One()
	require.NoError(t, err)
	interrupt("before")
	require.NoError(t, tx.UpdateMeta(tierBranch, shared.WithLockReason(git.LockReasonUser)))
	local.Frozen = true
	require.NoError(t, tx.UpdateLocalMeta(tierBranch, local))
	interrupt("after")
	before := refs()
	err = tx.Commit(ctx)
	require.Error(t, err)
	require.True(t, engine.IsConcurrentModificationError(err), "%v", err)
	require.Equal(t, before, refs(), "neither tier may move on rejection")

	// Retry immediately without rebuilding the engine or clearing its cache.
	retry := e.BeginTx("retry mixed write")
	stageTier(t, retry, sharedTier)
	stageTier(t, retry, localTier)
	require.NoError(t, retry.Commit(ctx))
	fresh := git.NewMetadataStore(r)
	shared, err = fresh.ReadMetadata(ctx, tierBranch).One()
	require.NoError(t, err)
	require.Equal(t, git.LockReasonUser, shared.GetLockReason())
	local, err = fresh.ReadLocalMetadata(ctx, tierBranch).One()
	require.NoError(t, err)
	require.True(t, local.Frozen)
	require.Equal(t, "2", readTierMarker(t, r, writer))
}
