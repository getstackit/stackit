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

// interruptCommitRunner cancels the operation as its commit starts.
type interruptCommitRunner struct {
	git.Runner
	cancel context.CancelFunc
}

func (g *interruptCommitRunner) CommitWithOptions(ctx context.Context, opts git.CommitOptions) error {
	g.cancel()
	return g.Runner.CommitWithOptions(ctx, opts)
}

func TestSquashCancellationRestoresBranch(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{"feature": "main"}).
		Checkout("feature").
		CommitChange("one", "one").
		CommitChange("two", "two")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g := &interruptCommitRunner{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil), cancel: cancel}
	eng, err := engine.NewEngine(t.Context(), engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: g})
	require.NoError(t, err)
	before, err := g.ReadRevisions(t.Context(), "feature").One()
	require.NoError(t, err)

	err = eng.SquashCurrentBranch(ctx, engine.SquashOptions{NoEdit: true})
	require.ErrorIs(t, err, context.Canceled)

	after, err := g.ReadRevisions(t.Context(), "feature").One()
	require.NoError(t, err)
	require.Equal(t, before, after, "a canceled squash must leave the branch's commits in place")
	s.ExpectBranch("feature")
}
