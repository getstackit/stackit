package git_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

func TestWorktreeComparison(t *testing.T) {
	t.Parallel()
	s := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
	ctx := t.Context()
	r := git.NewRunnerWithPath(s.Dir, nil)
	other := filepath.Join(t.TempDir(), "other")
	_, err := r.Run(ctx, "worktree", "add", "-b", "other", other)
	require.NoError(t, err)
	const file = " file with spaces "
	write := func(dir, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600))
	}
	write(s.Dir, "staged")
	_, err = r.Run(ctx, "add", "--", file)
	require.NoError(t, err)
	write(s.Dir, "unstaged")
	write(other, "untracked")
	index := filepath.Join(s.Dir, ".git", "index")
	before, err := os.ReadFile(index)
	require.NoError(t, err)
	c, err := git.NewWorktreeComparison(s.Dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, c.Close()) })
	left, err := c.Capture(ctx, git.WorktreePath(s.Dir))
	require.NoError(t, err)
	right, err := c.Capture(ctx, git.WorktreePath(other))
	require.NoError(t, err)
	a, err := c.Layers(ctx, left, left.Head)
	require.NoError(t, err)
	b, err := c.Layers(ctx, right, right.Head)
	require.NoError(t, err)
	require.Len(t, a, 2)
	require.Len(t, b, 1)
	require.Equal(t, []string{file}, a[0].Paths)
	shared, err := c.SharedPaths(ctx, a[0], b[0])
	require.NoError(t, err)
	require.Equal(t, []string{file}, shared)
	files, err := c.MergeConflicts(ctx, a[0].Commit, b[0].Commit)
	require.NoError(t, err)
	require.Equal(t, []string{file}, files)
	_, err = r.Run(ctx, "cat-file", "-e", right.Working)
	require.Error(t, err, "untracked contents must stay outside the repository")
	after, err := os.ReadFile(index)
	require.NoError(t, err)
	require.Equal(t, before, after)
	write(other, "changed")
	changed, err := c.Capture(ctx, git.WorktreePath(other))
	require.NoError(t, err)
	require.NotEqual(t, right, changed)
}
