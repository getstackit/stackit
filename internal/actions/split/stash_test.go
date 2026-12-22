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
	list                        string
	stageErr, commitErr, popErr error
	calls                       []string
}

func (e *stashEngine) StashPushStaged(_ context.Context, marker string) (string, error) {
	e.list = "stash@{0}: On feature: " + marker
	return "", nil
}

func (e *stashEngine) StashList(ctx context.Context) (string, error) { return e.list, ctx.Err() }

func (e *stashEngine) StashPopRef(_ context.Context, ref string) error {
	e.calls = append(e.calls, ref)
	return e.popErr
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
			eng.list = "stash@{0}: On other: user work\nstash@{1}" + eng.list[len("stash@{0}"):]
			if eng.stageErr != nil || eng.commitErr != nil {
				require.ErrorIs(t, err, failure)
			} else {
				require.NoError(t, err)
				require.ErrorIs(t, pop(), eng.popErr)
			}
			// Rollback after a failed or successful pop must never pop twice.
			require.ErrorIs(t, guard.Restore(t.Context(), failure), failure)
			require.Equal(t, []string{"stash@{1}", "feature"}, eng.calls)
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
	require.Equal(t, []string{"stash@{0}", "feature"}, eng.calls)
}

func TestMissingSplitStashLeavesUserWorkAlone(t *testing.T) {
	t.Parallel()
	eng := &stashEngine{}
	guard := actions.NewRewriteGuard(eng, engine.NewBranch("feature", nil))
	pop, err := stashAndCommitRemaining(t.Context(), eng, guard, "test", "keep")
	require.NoError(t, err)
	eng.list += "-another-stash"
	err = pop()
	require.ErrorContains(t, err, "was not found")
	require.ErrorContains(t, err, "check 'git stash list' for stackit-split-")
	require.ErrorIs(t, guard.Restore(t.Context(), err), err)
	require.Equal(t, []string{"feature"}, eng.calls)
}
