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

// cancelOnMixedReset cancels the operation once HEAD is detached.
type cancelOnMixedReset struct {
	git.Runner
	cancel context.CancelFunc
}

func (r cancelOnMixedReset) MixedReset(ctx context.Context, revision string) error {
	r.cancel()
	return r.Runner.MixedReset(ctx, revision)
}

func TestDetachAndResetBranchChangesReattachesOnFailure(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{"feature": "main"}).
		Checkout("feature")
	tip, err := s.Scene.Repo.GetRevision("feature")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	eng, err := engine.NewEngine(t.Context(), engine.Options{
		RepoRoot: s.Scene.Dir,
		Trunk:    "main",
		Git:      cancelOnMixedReset{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil), cancel: cancel},
	})
	require.NoError(t, err)

	err = eng.DetachAndResetBranchChanges(ctx, "feature")
	require.ErrorIs(t, err, context.Canceled)

	current, err := s.Scene.Repo.CurrentBranchName()
	require.NoError(t, err)
	require.Equal(t, "feature", current)
	restored, err := s.Scene.Repo.GetRevision("feature")
	require.NoError(t, err)
	require.Equal(t, tip, restored)
}
