package engine_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestRestackFrozenBranch(t *testing.T) {
	t.Parallel()
	t.Run("hard resets frozen branch to remote instead of rebase", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		// 1. Create a parent branch and a child branch
		s.CreateBranch("parent").
			Commit("parent change").
			CreateBranch("child").
			Commit("child change")

		// 2. Track them
		require.NoError(t, s.Engine.TrackBranch(t.Context(), "parent", "main"))
		require.NoError(t, s.Engine.TrackBranch(t.Context(), "child", "parent"))

		// 3. Freeze the child
		childBranch := s.Engine.GetBranch("child")
		_, err := s.Engine.SetFrozen(t.Context(), engine.BranchesOf(childBranch), engine.BranchFrozen)
		require.NoError(t, err)

		// 4. Simulate remote state: child has a different SHA on remote
		s.CreateBranch("temp").
			Commit("remote change")
		remoteSha, err := s.Engine.GetBranch("temp").Revision(t.Context())
		require.NoError(t, err)

		// Create the remote ref manually as a local branch named 'origin/child'
		// so resolveRefHashInternal can find it when looking for 'origin/child'.
		s.RunGit("update-ref", "refs/heads/origin/child", remoteSha)

		// 5. Restack the branch
		batchRes, err := s.Engine.RestackBranches(t.Context(), engine.BranchesOf(childBranch), engine.RestackOpts{})
		require.NoError(t, err)
		require.Equal(t, engine.RestackDone, batchRes.Results["child"].Result)

		// Rebuild the engine to refresh its internal cache
		require.NoError(t, s.Engine.Rebuild(t.Context(), "main"))

		// 6. Verify it was hard reset to remoteSha
		newLocalSha, err := s.Scene.Repo.GetBranchSHA("child")
		require.NoError(t, err)
		require.Equal(t, remoteSha, newLocalSha)
	})

	t.Run("skips restack if frozen branch matches remote", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		s.CreateBranch("parent").
			Commit("parent change").
			CreateBranch("child").
			Commit("child change")

		require.NoError(t, s.Engine.TrackBranch(t.Context(), "parent", "main"))
		require.NoError(t, s.Engine.TrackBranch(t.Context(), "child", "parent"))

		childBranch := s.Engine.GetBranch("child")
		_, err := s.Engine.SetFrozen(t.Context(), engine.BranchesOf(childBranch), engine.BranchFrozen)
		require.NoError(t, err)

		localSha, _ := childBranch.Revision(t.Context())
		s.RunGit("update-ref", "refs/remotes/origin/child", localSha)

		batchRes, err := s.Engine.RestackBranches(t.Context(), engine.BranchesOf(childBranch), engine.RestackOpts{})
		require.NoError(t, err)
		require.Equal(t, engine.RestackUnneeded, batchRes.Results["child"].Result)
	})
}

func TestFrozenRestackProtectsUntrackedFilesFromRemote(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"ordinary", "validated"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("child")
			child := s.Engine.GetBranch("child")
			branches := engine.BranchesOf(child)
			_, err := s.Engine.SetFrozen(ctx, branches, engine.BranchFrozen)
			require.NoError(t, err)

			// Only the remote tip contains incoming.txt. Checking the parent's
			// tree would miss the collision and let reset overwrite our file.
			path := filepath.Join(s.Scene.Dir, "incoming.txt")
			s.Checkout("child").CreateBranch("remote-child")
			require.NoError(t, os.WriteFile(path, []byte("remote"), 0o600))
			s.RunGit("add", "incoming.txt").RunGit("commit", "-m", "remote change")
			s.RunGit("update-ref", "refs/remotes/origin/child", "HEAD").Checkout("child")
			require.NoError(t, os.WriteFile(path, []byte("local draft"), 0o600))

			apply := func() (engine.RestackBatchResult, error) {
				return s.Engine.RestackBranches(ctx, branches, engine.RestackOpts{})
			}
			if mode == "validated" {
				plan, err := s.Engine.PlanRestack(ctx, branches)
				require.NoError(t, err)
				prepared, report, err := s.Engine.PrepareRestack(ctx, plan, engine.ValidateRebasesOpts{})
				require.NoError(t, err)
				require.True(t, report.Success)
				apply = func() (engine.RestackBatchResult, error) {
					return s.Engine.ApplyRestack(ctx, branches, prepared, engine.RestackOpts{})
				}
			}
			refs := []string{"child", git.MetadataRefName("child")}
			before := s.Git.ReadRevisions(ctx, refs...).Values()
			require.Len(t, before, len(refs))
			batch, err := apply()
			require.NoError(t, err)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "local draft", string(data))
			require.Contains(t, batch.Results["child"].HeldBy, "untracked")
			require.Equal(t, before, s.Git.ReadRevisions(ctx, refs...).Values())

			// Moving the same draft out of the incoming tree should unblock
			// the frozen reset and leave the unrelated file untouched.
			draft := filepath.Join(s.Scene.Dir, "draft.txt")
			require.NoError(t, os.Rename(path, draft))
			batch, err = apply()
			require.NoError(t, err)
			require.Empty(t, batch.Results["child"].HeldBy)
			tips := s.Git.ReadRevisions(ctx, "child", "refs/remotes/origin/child").Values()
			require.Len(t, tips, 2)
			require.Equal(t, tips["refs/remotes/origin/child"], tips["child"])
			data, err = os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "remote", string(data))
			data, err = os.ReadFile(draft)
			require.NoError(t, err)
			require.Equal(t, "local draft", string(data))
		})
	}
}
