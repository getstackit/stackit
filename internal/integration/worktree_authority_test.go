package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
)

// Pause the outer command inside the real CLI context lifetime. A second
// invocation uses a different checkout of the same common Git directory.
func TestWorktreeAuthority(t *testing.T) {
	t.Parallel()
	for _, outer := range []string{"modify", "create", "worktree attach", "worktree repair", "worktree detach", "undo", "abort"} {
		t.Run(outer, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.SetWorktreeBasePath(t.TempDir()).Run("wt create worker")
			peer := sh.InWorktree(sh.GetWorktreePath("worker"))
			peer.WriteFile("work", "draft").Run("create topic -m topic")
			cmd := &cobra.Command{Use: "stackit"}
			for part := range strings.FieldsSeq(outer) {
				sub := &cobra.Command{Use: part}
				cmd.AddCommand(sub)
				cmd = sub
			}
			cmd.SetContext(t.Context())
			transfer := strings.HasPrefix(outer, "worktree ") || outer == "undo" || outer == "abort"
			here, other := peer, sh
			if transfer {
				here, other = sh, peer
			}
			err := common.RunWithOptions(cmd, app.GlobalOptions{Cwd: here.Dir()}, func(*app.Context) error {
				if transfer {
					other.RunExpectError("modify -m stale").OutputContains("cannot reserve worktree ownership")
					other.RunExpectError("create stale").OutputContains("cannot reserve worktree ownership")
				}
				other.RunExpectError("wt detach worker --force").OutputContains("cannot reserve worktree ownership")
				other.RunExpectError("wt attach topic").OutputContains("cannot reserve worktree ownership")
				other.RunExpectError("wt repair").OutputContains("cannot reserve worktree ownership")
				return nil
			})
			require.NoError(t, err)
			peer.OnBranch("topic").Run("modify -m fresh")
			sh.Run("wt detach worker")
			sh.ExpectBranchParent("topic", "main")
		})
	}
}

// Exit inside the callback without running deferred unlocks.
func TestCommandLockCrash(t *testing.T) {
	t.Parallel()
	const key = "STACKIT_TEST_CRASH_CHECKOUT"
	if cwd := os.Getenv(key); cwd != "" {
		cmd := &cobra.Command{Use: "stackit"}
		undo := &cobra.Command{Use: "undo"}
		cmd.AddCommand(undo)
		undo.SetContext(t.Context())
		err := common.RunWithOptions(undo, app.GlobalOptions{Cwd: cwd}, func(*app.Context) error {
			ready := filepath.Join(cwd, "ready")
			require.NoError(t, os.WriteFile(ready, nil, 0600))
			require.Eventually(t, func() bool {
				_, err := os.Stat(ready)
				return os.IsNotExist(err)
			}, 15*time.Second, 10*time.Millisecond)
			os.Exit(42)
			return nil
		})
		t.Fatal(err)
	}
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create worker")
	path := sh.GetWorktreePath("worker")
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCommandLockCrash$")
	child.Env = append(os.Environ(), key+"="+path)
	ready := filepath.Join(path, "ready")
	require.NoError(t, child.Start())
	defer func() {
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(ready)
		return err == nil
	}, 10*time.Second, 10*time.Millisecond)
	sh.RunExpectError("wt repair").OutputContains("cannot reserve worktree ownership")
	require.NoError(t, os.Remove(ready))
	var exit *exec.ExitError
	require.ErrorAs(t, child.Wait(), &exit)
	require.Equal(t, 42, exit.ExitCode())
	sh.Run("wt detach worker")
	require.NoDirExists(t, path)
}
