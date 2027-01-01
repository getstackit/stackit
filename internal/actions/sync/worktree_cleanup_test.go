package sync_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/sync"
	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestSyncCleansOrphanedWorktrees(t *testing.T) {
	t.Parallel()
	t.Run("cleans worktree when stack root branch is deleted", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewRemoteScenario(t)

		// Create a branch that will become a stack root
		s.CreateBranch("feature-branch").Commit("feature change")
		s.TrackBranch("feature-branch", "main")

		// Register a fake worktree for this branch (we won't actually create the worktree dir)
		err := s.Engine.RegisterWorktree(t.Context(), engine.WorktreeRegistration{AnchorBranch: "feature-branch", Path: "/tmp/fake-worktree-path"})
		require.NoError(t, err)

		// Verify worktree is registered
		wt, err := s.Engine.GetWorktreeForStack(t.Context(), "feature-branch")
		require.NoError(t, err)
		require.NotNil(t, wt)

		// Delete the branch (simulating what happens when PR is merged and branch is cleaned)
		s.Checkout("main")
		err = s.Engine.DeleteBranch(s.Context.Context, s.Engine.GetBranch("feature-branch"))
		require.NoError(t, err)

		// Run sync - this should clean up the orphaned worktree registration
		handler := &sync.NullHandler{}
		err = sync.Action(s.Context.Context, sync.DepsFrom(s.Context), sync.Options{}, handler)
		require.NoError(t, err)

		// Verify worktree registration was cleaned up
		wt, err = s.Engine.GetWorktreeForStack(t.Context(), "feature-branch")
		require.NoError(t, err)
		require.Nil(t, wt, "worktree registration should be removed after branch deletion")
	})

	t.Run("preserves worktree when stack root branch still exists", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewRemoteScenario(t)

		// Create and track a branch
		s.CreateBranch("feature-branch").Commit("feature change")
		s.TrackBranch("feature-branch", "main")

		// Register a worktree for this branch
		err := s.Engine.RegisterWorktree(t.Context(), engine.WorktreeRegistration{AnchorBranch: "feature-branch", Path: "/tmp/fake-worktree-path"})
		require.NoError(t, err)

		// Go back to main and run sync
		s.Checkout("main")
		handler := &sync.NullHandler{}
		err = sync.Action(s.Context.Context, sync.DepsFrom(s.Context), sync.Options{}, handler)
		require.NoError(t, err)

		// Verify worktree registration is preserved
		wt, err := s.Engine.GetWorktreeForStack(t.Context(), "feature-branch")
		require.NoError(t, err)
		require.NotNil(t, wt, "worktree registration should be preserved when branch exists")
	})

	t.Run("preserves registration when worktree removal fails", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewRemoteScenario(t)

		worktreePath := filepath.Join(t.TempDir(), "not-a-git-worktree")
		require.NoError(t, os.MkdirAll(worktreePath, 0o755))

		err := s.Engine.RegisterWorktree(t.Context(), engine.WorktreeRegistration{AnchorBranch: "missing-anchor", Path: engine.WorktreePath(worktreePath)})
		require.NoError(t, err)

		handler := &sync.NullHandler{}
		err = sync.Action(s.Context.Context, sync.DepsFrom(s.Context), sync.Options{}, handler)
		require.NoError(t, err)

		wt, err := s.Engine.GetWorktreeForStack(t.Context(), "missing-anchor")
		require.NoError(t, err)
		require.NotNil(t, wt, "registration should be preserved when physical worktree removal fails")
		canonicalWorktreePath, err := filepath.EvalSymlinks(worktreePath)
		require.NoError(t, err)
		canonicalRegisteredPath, err := filepath.EvalSymlinks(wt.Path.String())
		require.NoError(t, err)
		require.Equal(t, canonicalWorktreePath, canonicalRegisteredPath)
	})
}

func TestSyncKeepsPlainGitCommitsOnWorktreeAnchor(t *testing.T) {
	t.Parallel()
	s := scenario.NewRemoteScenario(t)
	ctx := t.Context()
	anchor, err := worktree.CreateAction(ctx, worktree.Deps{
		Engine:   s.Engine,
		Out:      s.Context.Output,
		Log:      s.Context.Logger,
		RepoRoot: s.Context.RepoRoot,
		Config:   s.Context.Config,
	}, worktree.CreateOptions{Name: "pending"})
	require.NoError(t, err)
	s.RunGit("-C", anchor.Path.String(), "commit", "--allow-empty", "-m", "local work")
	tip, err := s.Scene.Repo.GetRevision(anchor.AnchorBranch)
	require.NoError(t, err)

	out := output.NewTestOutput()
	deps := sync.DepsFrom(s.Context)
	deps.Out = out
	require.NoError(t, sync.Action(ctx, deps, sync.Options{}, &sync.NullHandler{}))
	require.NotContains(t, out.String(), "Worktree cleanup:")
	w, err := s.Engine.GetWorktreeForStack(ctx, anchor.AnchorBranch)
	require.NoError(t, err)
	require.NotNil(t, w)
	require.DirExists(t, anchor.Path.String())
	got, err := s.Scene.Repo.GetRevision(anchor.AnchorBranch)
	require.NoError(t, err)
	require.Equal(t, tip, got)

	out.Reset()
	engineWithReadFailure, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: deniedRecoveryRef{
		Runner: git.NewRunnerWithPath(s.Scene.Dir, nil), ref: engine.WorktreeAnchorRecoveryRef(anchor.AnchorBranch, tip),
	}})
	require.NoError(t, err)
	deps.Engine = engineWithReadFailure
	deps.Cleanup.Engine = engineWithReadFailure
	require.NoError(t, sync.Action(ctx, deps, sync.Options{}, &sync.NullHandler{}))
	require.Contains(t, out.String(), "Worktree cleanup: permission denied")
	require.DirExists(t, anchor.Path.String())
}

type deniedRecoveryRef struct {
	git.Runner
	ref string
}

func (g deniedRecoveryRef) ListRefs(ctx context.Context, prefix string) (map[string]string, error) {
	if prefix == g.ref {
		return nil, fs.ErrPermission
	}
	return g.Runner.ListRefs(ctx, prefix)
}
