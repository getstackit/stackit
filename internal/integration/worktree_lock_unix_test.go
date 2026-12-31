//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package integration

import (
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func assertClaimLockHeld(t *testing.T, path git.WorktreePath) {
	t.Helper()
	dir, err := os.Open(git.GetGitDir(path.String()))
	require.NoError(t, err)
	defer func() { _ = dir.Close() }()
	require.ErrorIs(t, syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}
