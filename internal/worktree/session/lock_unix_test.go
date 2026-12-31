//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSessionLockCrash(t *testing.T) {
	t.Parallel()
	if admin := os.Getenv("STACKIT_TEST_LOCK_DIR"); admin != "" {
		require.NoError(t, WithLock(admin, func() error {
			require.NoError(t, os.WriteFile(filepath.Join(admin, "ready"), nil, 0600))
			time.Sleep(time.Minute)
			return nil
		}))
		return
	}
	admin := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSessionLockCrash$")
	cmd.Env = append(os.Environ(), "STACKIT_TEST_LOCK_DIR="+admin)
	require.NoError(t, cmd.Start())
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(admin, "ready")); return err == nil }, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, cmd.Process.Kill())
	require.Error(t, cmd.Wait())
	require.NoError(t, WithLock(admin, func() error { return nil }))
}
