//go:build !(linux || darwin || freebsd || openbsd || netbsd || dragonfly)

package integration

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func assertClaimLockHeld(t *testing.T, path git.WorktreePath) {
	t.Helper()
	require.DirExists(t, filepath.Join(git.GetGitDir(path.String()), "stackit-session.lock"))
}
