package split

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

type stashEngine struct {
	changeSplitEngine
	saved                       git.SplitSelection
	stageErr, commitErr, popErr error
	calls                       []string
}

func (e *stashEngine) SaveSplit(_ context.Context, marker string) (git.SplitSelection, error) {
	e.saved = git.SplitSelection{Ref: marker, SHA: "selection"}
	return e.saved, nil
}

func (e *stashEngine) RestoreSplit(ctx context.Context, saved git.SplitSelection) error {
	if saved != e.saved {
		return errors.New("unexpected selection")
	}
	e.calls = append(e.calls, saved.SHA)
	return errors.Join(ctx.Err(), e.popErr)
}

func (e *stashEngine) StageAll(context.Context) error { return e.stageErr }

func (e *stashEngine) Commit(context.Context, git.CommitOptions) error { return e.commitErr }

func (e *stashEngine) ForceCheckoutBranch(_ context.Context, b engine.Branch) error {
	e.calls = append(e.calls, b.Name())
	return nil
}

func TestSplitStashRecovery(t *testing.T) {
	t.Parallel()
	failure := errors.New("failure")
	for _, tc := range []struct {
		name string
		eng  stashEngine
	}{
		{"stage", stashEngine{stageErr: failure}},
		{"commit", stashEngine{commitErr: failure}},
		{"pop", stashEngine{popErr: failure}},
		{"after pop", stashEngine{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eng := &tc.eng
			guard := actions.NewRewriteGuard(eng, engine.NewBranch("feature", nil))
			pop, err := stashAndCommitRemaining(t.Context(), eng, guard, "test", "keep")
			if eng.stageErr != nil || eng.commitErr != nil {
				require.ErrorIs(t, err, failure)
			} else {
				require.NoError(t, err)
				require.ErrorIs(t, pop.apply(), eng.popErr)
			}
			// Rollback after a failed or successful pop must never pop twice.
			require.ErrorIs(t, guard.Restore(t.Context(), failure), failure)
			require.Equal(t, []string{"selection", "feature"}, eng.calls)
		})
	}
}

func TestCanceledSplitStillPopsStash(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	eng := &stashEngine{}
	guard := actions.NewRewriteGuard(eng, engine.NewBranch("feature", nil))
	_, err := stashAndCommitRemaining(ctx, eng, guard, "test", "keep")
	require.NoError(t, err)
	cancel()
	require.ErrorIs(t, guard.Restore(ctx, ctx.Err()), context.Canceled)
	require.Equal(t, []string{"selection", "feature"}, eng.calls)
}
