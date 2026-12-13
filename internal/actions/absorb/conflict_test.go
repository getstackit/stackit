package absorb

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestAbortOwnsOnlySavedAbsorb(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a")
	s.Checkout("a")
	stageFile(t, s, "a_test.txt", "staged")
	_, err := s.Engine.SaveAbsorb(t.Context(), "a", "")
	require.NoError(t, err)
	stageFile(t, s, "a_test.txt", "other")
	s.RunGit("stash", "push", "-m", "unrelated stackit-absorb-temp")
	s.RunGit("checkout", "--detach", "HEAD")
	s.Rebuild()
	require.True(t, IsAbsorbInProgress(t.Context(), deps(s)))
	stageFile(t, s, "a_test.txt", "new edits")
	require.Error(t, Abort(t.Context(), deps(s)))
	require.Equal(t, "new edits", gitOutput(t, s, "show", ":a_test.txt"))
	s.RunGit("stash", "push", "-m", "more work")
	require.NoError(t, Abort(t.Context(), deps(s)))
	require.Equal(t, "a", gitOutput(t, s, "branch", "--show-current"))
	require.Equal(t, "staged", gitOutput(t, s, "show", ":a_test.txt"))
	require.Contains(t, gitOutput(t, s, "stash", "list"), "unrelated")
	require.False(t, IsAbsorbInProgress(t.Context(), deps(s)))
}

func TestAbsorbPreservesAllLayers(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	s.Checkout("c")
	stageFile(t, s, "tool", "tool")
	stageFile(t, s, "obsolete", "gone")
	stageFile(t, s, "asset", "\x00binary")
	s.RunGit("commit", "-m", "add fixtures")
	s.Rebuild()
	s.RunGit("mv", "b_test.txt", "moved")
	s.RunGit("rm", "obsolete", "asset")
	require.NoError(t, os.Chmod(filepath.Join(s.Scene.Dir, "tool"), 0755))
	stageFile(t, s, "empty", "")
	stageFile(t, s, "a_test.txt", "feedback\n")
	s.RunGit("add", "-u")
	require.NoError(t, os.WriteFile(filepath.Join(s.Scene.Dir, "a_test.txt"), []byte("work in progress\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(s.Scene.Dir, "notes"), []byte("untracked"), 0600))
	before := gitOutput(t, s, "write-tree")
	require.NoError(t, Action(t.Context(), deps(s), Options{Force: true}, nil))
	require.Equal(t, before, gitOutput(t, s, "write-tree"))
	require.Equal(t, "feedback", gitOutput(t, s, "show", "HEAD:a_test.txt"))
	require.Contains(t, gitOutput(t, s, "diff"), "work in progress")
	require.NoFileExists(t, filepath.Join(s.Scene.Dir, "obsolete"))
	require.NoFileExists(t, filepath.Join(s.Scene.Dir, "asset"))
	require.FileExists(t, filepath.Join(s.Scene.Dir, "notes"))
	require.Empty(t, gitOutput(t, s, "stash", "list"))
}
