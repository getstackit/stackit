package archive_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/archive"
	"github.com/getstackit/stackit/testhelpers"
)

// Exercise the filesystem operations without depending on a Unix shell.
func TestArchiveRoundTrip(t *testing.T) {
	t.Parallel()
	repo, err := testhelpers.NewGitRepo(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, repo.CreateChangeAndCommit("tracked", ""))
	dir := filepath.Join(t.TempDir(), "linked checkout")
	require.NoError(t, repo.RunGitCommand("worktree", "add", "-b", "topic", dir))
	path := git.WorktreePath(dir)
	draft := filepath.Join(dir, "draft")
	require.NoError(t, os.WriteFile(draft, []byte("local"), 0600))

	_, err = archive.Park(t.Context(), path, false)
	require.NoError(t, err)
	require.True(t, archive.Exists(path))
	require.NoFileExists(t, draft)
	_, err = archive.Park(t.Context(), path, true)
	require.NoError(t, err)
	require.False(t, archive.Exists(path))
	got, err := os.ReadFile(draft)
	require.NoError(t, err)
	require.Equal(t, "local", string(got))
	require.NoError(t, repo.RunGitCommand("worktree", "lock", dir))
	require.NoError(t, repo.RunGitCommand("worktree", "unlock", dir))
}
