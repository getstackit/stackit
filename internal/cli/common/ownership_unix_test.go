//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package common

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOwnershipLockFollowsSharedPermissions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "git", "init", "--shared=group", "--quiet", dir)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	path := filepath.Join(dir, ".git", "stackit-ownership.lock")
	release, err := tryOwnershipLock(path, true)
	require.NoError(t, err)
	release()
	first, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o660), first.Mode().Perm()&0o660)

	release, err = tryOwnershipLock(path, true)
	require.NoError(t, err)
	release()
	second, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(first, second), "the lock inode must stay in place")
}
