package actions

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

type fakeRewriteEngine struct {
	calls       []string
	checkoutErr error
	refErr      error
}

func (f *fakeRewriteEngine) DetachAndResetBranchChanges(_ context.Context, branchName string) error {
	f.calls = append(f.calls, "detach "+branchName)
	return nil
}

func (f *fakeRewriteEngine) ForceCheckoutBranch(ctx context.Context, branch engine.Branch) error {
	f.calls = append(f.calls, "checkout "+branch.Name())
	return errors.Join(ctx.Err(), f.checkoutErr)
}

func (f *fakeRewriteEngine) UpdateBranchRefCAS(ctx context.Context, update git.BranchRefUpdate) error {
	f.calls = append(f.calls, "ref "+update.Branch+" "+update.NewRevision+" "+update.ExpectedOld)
	return errors.Join(ctx.Err(), f.refErr)
}

func TestRewriteGuard(t *testing.T) {
	t.Parallel()
	branch := engine.NewBranch("feat", nil)
	opErr := errors.New("boom")

	t.Run("released guard does not restore", func(t *testing.T) {
		t.Parallel()
		eng := &fakeRewriteEngine{}
		run := func() (err error) {
			guard, err := DetachForRewrite(t.Context(), eng, branch)
			require.NoError(t, err)
			defer guard.RestoreUnlessReleased(t.Context(), &err)
			guard.Release()
			return nil
		}
		require.NoError(t, run())
		require.Equal(t, []string{"detach feat"}, eng.calls)
	})

	t.Run("failure runs hooks in reverse, resets ref, then checks out", func(t *testing.T) {
		t.Parallel()
		eng := &fakeRewriteEngine{}
		run := func() (err error) {
			guard, err := DetachForRewrite(t.Context(), eng, branch)
			require.NoError(t, err)
			defer guard.RestoreUnlessReleased(t.Context(), &err)
			guard.OnRestore(func() { eng.calls = append(eng.calls, "hook1") })
			guard.OnRestore(func() { eng.calls = append(eng.calls, "hook2") })
			guard.RestoreRefTo("abc123", "published")
			return opErr
		}
		require.ErrorIs(t, run(), opErr)
		require.Equal(t, []string{"detach feat", "hook2", "hook1", "ref feat abc123 published", "checkout feat"}, eng.calls)
	})

	t.Run("canceling the operation still restores the branch", func(t *testing.T) {
		t.Parallel()
		eng := &fakeRewriteEngine{}
		ctx, cancel := context.WithCancel(t.Context())
		guard := NewRewriteGuard(eng, branch)
		guard.RestoreRefTo("abc123", "published")
		cancel()
		require.Equal(t, context.Canceled, guard.Restore(ctx, ctx.Err()), "no recovery warning")
		require.Equal(t, []string{"ref feat abc123 published", "checkout feat"}, eng.calls)
	})

	t.Run("restore failure wraps rather than masks the error", func(t *testing.T) {
		t.Parallel()
		eng := &fakeRewriteEngine{checkoutErr: errors.New("locked")}
		err := NewRewriteGuard(eng, branch).Restore(t.Context(), opErr)
		require.ErrorIs(t, err, opErr)
		require.ErrorContains(t, err, "run 'git checkout feat' to recover")
	})

	t.Run("ref restore failure skips checkout and gives recovery command", func(t *testing.T) {
		t.Parallel()
		eng := &fakeRewriteEngine{refErr: errors.New("cas")}
		guard := NewRewriteGuard(eng, branch)
		guard.RestoreRefTo("abc123", "published")
		err := guard.Restore(t.Context(), opErr)
		require.ErrorIs(t, err, opErr)
		require.ErrorContains(t, err, "run 'git branch recovered-split abc123' to recover")
		require.Equal(t, []string{"ref feat abc123 published"}, eng.calls)
	})
}
