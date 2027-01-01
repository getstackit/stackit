package integration

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/testhelpers"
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
					expectOwnershipBusy(t, other.Dir(), "modify", "-m", "stale")
					expectOwnershipBusy(t, other.Dir(), "create", "stale")
					expectOwnershipBusy(t, other.Dir(), "undo", "--yes")
					expectOwnershipBusy(t, other.Dir(), "abort", "--force")
				}
				expectOwnershipBusy(t, other.Dir(), "wt", "detach", "worker", "--force")
				expectOwnershipBusy(t, other.Dir(), "wt", "attach", "topic")
				expectOwnershipBusy(t, other.Dir(), "wt", "repair")
				return nil
			})
			require.NoError(t, err)
			peer.OnBranch("topic").Run("modify -m fresh")
			sh.Run("wt detach worker")
			sh.ExpectBranchParent("topic", "main")
		})
	}
}

// The owner remains paused while a conflicting command waits for its deadline.
func expectOwnershipBusy(t *testing.T, cwd string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	root := cli.NewRootCmd("test", "test", "test")
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs(append([]string{"--no-interactive", "--cwd", cwd}, args...))
	require.ErrorIs(t, root.ExecuteContext(ctx), context.DeadlineExceeded)
}

func TestConcurrentWorktreeRemoval(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	binary := testhelpers.GetSharedBinaryPath()
	require.NoError(t, testhelpers.GetBinaryError())
	for i := range 8 {
		sh.Run(fmt.Sprintf("wt create parallel-%d", i))
	}
	for i := range 8 {
		name := fmt.Sprintf("parallel-%d", i)
		path := sh.GetWorktreePath(name)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.CommandContext(t.Context(), binary, "--no-interactive", "wt", "remove", name)
			cmd.Dir = sh.Dir()
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			require.NoDirExists(t, path)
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
	expectOwnershipBusy(t, sh.Dir(), "wt", "repair")
	require.NoError(t, os.Remove(ready))
	var exit *exec.ExitError
	require.ErrorAs(t, child.Wait(), &exit)
	require.Equal(t, 42, exit.ExitCode())
	sh.Run("wt detach worker")
	require.NoDirExists(t, path)
}
