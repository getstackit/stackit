package integration

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree"
	"github.com/getstackit/stackit/internal/worktree/session"
)

type claimDuringScan struct {
	git.Runner
	claim *session.Record
}

// Pause cleanup at its ignored-file scan, after the initial session check.
func (r *claimDuringScan) ListIgnoredFiles(ctx context.Context, path git.WorktreePath) ([]string, error) {
	var err error
	r.claim, err = session.Claim(path, session.ClaimOptions{PID: os.Getpid(), Tool: "worker"})
	if err != nil {
		return nil, err
	}
	return r.Runner.ListIgnoredFiles(ctx, path)
}

func TestClaimDuringCleanup(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create runner")
	path := git.WorktreePath(sh.GetWorktreePath("runner"))
	r := &claimDuringScan{Runner: git.NewRunnerWithPath(sh.Dir(), nil)}
	for _, policy := range []worktree.RemovalPolicy{worktree.RemovalAutomatic, worktree.RemovalCleanup, worktree.RemovalDiscardChanges, worktree.RemovalRespectChanges} {
		removed, err := worktree.RemovePath(t.Context(), r, path, policy)
		require.ErrorContains(t, err, "active worktree session")
		require.False(t, removed)
		require.NotNil(t, r.claim)
		require.DirExists(t, path.String())
		require.Equal(t, r.claim.ID, session.Read(path).ID)
	}
	sh.Run("wt prune")
	require.DirExists(t, path.String())
	_, err := session.Claim(path, session.ClaimOptions{PID: os.Getpid(), Release: r.claim.ID})
	require.NoError(t, err)
	sh.Run("wt prune")
	require.NoDirExists(t, path.String())
	_, err = session.Claim(path, session.ClaimOptions{PID: os.Getpid(), Tool: "late"})
	require.Error(t, err)
}

type lockProbe struct {
	worktree.WorktreeRemover
	t     *testing.T
	calls int
}

func (r *lockProbe) RemoveWorktree(_ context.Context, path git.WorktreePath) error {
	r.calls++
	// Try to enter the claim critical section at the exact point Git is called.
	assertClaimLockHeld(r.t, path)
	return nil
}

func (r *lockProbe) ForceRemoveWorktree(ctx context.Context, path git.WorktreePath) error {
	return r.RemoveWorktree(ctx, path)
}

func TestRemovalHoldsClaimLock(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create locked")
	path := git.WorktreePath(sh.GetWorktreePath("locked"))
	r := &lockProbe{t: t}
	for _, policy := range []worktree.RemovalPolicy{worktree.RemovalCleanup, worktree.RemovalRespectChanges, worktree.RemovalDiscardChanges} {
		removed, err := worktree.RemovePath(t.Context(), r, path, policy)
		require.NoError(t, err)
		require.True(t, removed)
	}
	require.Equal(t, 3, r.calls)
}
