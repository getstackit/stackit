package modify_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/getstackit/stackit/internal/app/actiondeps"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/modify"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func deps(s *scenario.Scenario) modify.Deps {
	return modify.Deps{
		Engine:       s.Context.Engine,
		MutationDeps: actiondeps.Mutation(s.Context),
		RepoRoot:     s.Context.RepoRoot,
		Verify:       s.Context.Verify,
	}
}

func TestAction_Stdin(t *testing.T) {
	t.Run("reads commit message from stdin in non-interactive mode", func(t *testing.T) {
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
		s.WithInitialCommit()

		// Create a branch with a commit to modify
		s.CreateBranch("feature")
		s.CommitChange("file1", "original message")

		// Create a change to stage for amendment
		err := s.Scene.Repo.CreateChange("staged content", "test-file", false)
		require.NoError(t, err)

		// Mock stdin
		oldStdin := os.Stdin
		defer func() { os.Stdin = oldStdin }()
		r, w, _ := os.Pipe()
		os.Stdin = r

		expectedMessage := "feat: modified message from stdin"
		go func() {
			_, _ = w.WriteString(expectedMessage)
			_ = w.Close()
		}()

		// Scenario already calls term.SetInteractive(false)

		opts := modify.Options{
			All: true,
		}
		err = modify.Action(t.Context(), deps(s), opts)
		require.NoError(t, err)

		// Verify commit message was updated
		commits, err := s.Scene.Repo.ListCurrentBranchCommitMessages()
		require.NoError(t, err)
		require.Contains(t, commits, expectedMessage)
		require.NotContains(t, commits, "original message")
	})
}

func TestModifyPromptsBeforeSnapshotAndRespectsPartialIndex(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
	s.CreateBranch("feature").CommitChange("file", "initial").TrackBranch("feature", "main")
	require.NoError(t, s.Scene.Repo.CreateChange("work", "new", true))
	d := deps(s)
	calls := 0
	d.PromptStageChanges = func(tracked, untracked int) (git.StagingOptions, error) {
		calls++
		require.Zero(t, tracked)
		require.Equal(t, 1, untracked)
		return git.StagingOptions{}, errors.ErrCanceled
	}
	before, err := s.Context.Engine.Snapshots()
	require.NoError(t, err)
	err = modify.Action(t.Context(), d, modify.Options{NoEdit: true})
	require.ErrorIs(t, err, errors.ErrCanceled)
	after, err := s.Context.Engine.Snapshots()
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.NoError(t, s.Scene.Repo.CreateChange("staged", "staged", false))
	require.NoError(t, modify.Action(t.Context(), d, modify.Options{NoEdit: true}))
	require.Equal(t, 1, calls)
	status, err := s.Context.Engine.GetWorkingTreeStatus(t.Context())
	require.NoError(t, err)
	require.True(t, status.Untracked)
	require.False(t, status.Staged)
}

func TestModifySelectedFiles(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
	s.CreateBranch("feature").CommitChange("file", "initial").TrackBranch("feature", "main")
	for _, name := range []string{"selected", "other"} {
		require.NoError(t, os.WriteFile(filepath.Join(s.Scene.Dir, name), []byte("new"), 0600))
	}
	d := deps(s)
	d.PromptStageChanges = func(int, int) (git.StagingOptions, error) {
		return git.StagingOptions{Paths: []string{"selected"}}, nil
	}
	require.NoError(t, modify.Action(t.Context(), d, modify.Options{NoEdit: true}))
	files, err := s.Context.Engine.GetUntrackedFiles(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"other"}, files)
}
