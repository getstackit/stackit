package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/session"
	"github.com/getstackit/stackit/testhelpers"
)

// Keep a real foreground shell alive on a pipe while other checkouts act on
// the repository. Closing the pipe lets it exit even if the launcher died.
func startWorktreeSession(t *testing.T, sh *TestShell) (*exec.Cmd, *os.File, string) {
	t.Helper()
	base := t.TempDir()
	sh.SetWorktreeBasePath(base)
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = writer.Close() })
	defer reader.Close()

	binary := testhelpers.GetSharedBinaryPath()
	require.NoError(t, testhelpers.GetBinaryError())
	cmd := exec.CommandContext(t.Context(), binary, "--no-interactive", "wt", "run", "--name", "demo",
		"--", "/bin/sh", "-c", "read answer || exit 0", "private-argument")
	cmd.Dir = sh.Dir()
	cmd.Stdin = reader
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = writer.Close()
			_ = cmd.Wait()
		}
	})
	path := filepath.Join(base, "demo")
	require.Eventually(t, func() bool {
		r := session.Read(git.WorktreePath(path))
		return r != nil && r.State == session.Running
	}, 10*time.Second, 20*time.Millisecond)
	return cmd, writer, path
}

func TestWorktreeSessionCleanup(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	cmd, writer, path := startWorktreeSession(t, sh)

	sh.Run("wt prune --dry-run").OutputContains("active worktree session")
	sh.Run("wt prune").OutputContains("active worktree session")
	sh.RunExpectError("wt remove demo --force").OutputContains("active worktree session")
	sh.RunExpectError("wt detach demo --force").OutputContains("active worktree session")
	sh.Run("sync")
	require.DirExists(t, path)

	// A merged branch would normally free its checkout ahead of anchor cleanup.
	sh.InWorktree(path).WriteFile("feature.txt", "work").Run("create feature -m feature")
	SimulateMerge(sh, "feature")
	sh.Run("sync")
	require.FileExists(t, filepath.Join(path, "feature.txt"))
	sh.InWorktree(path).OnBranch("feature")

	require.NoError(t, writer.Close())
	require.NoError(t, cmd.Wait())
	sh.Run("sync")
	require.NoDirExists(t, path)
}

func TestWorktreeSessionSurvivesLauncherCrash(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	cmd, writer, path := startWorktreeSession(t, sh)
	require.NoError(t, cmd.Process.Kill())
	require.Error(t, cmd.Wait())

	sh.Run("wt list --json")
	var list struct {
		Worktrees []struct {
			Session   *session.Record `json:"session"`
			CanRemove bool            `json:"can_remove"`
			CanDetach bool            `json:"can_detach"`
		}
	}
	require.NoError(t, json.Unmarshal([]byte(sh.Output()), &list))
	require.Len(t, list.Worktrees, 1)
	entry := list.Worktrees[0]
	require.NotNil(t, entry.Session)
	require.Equal(t, session.Running, entry.Session.State)
	require.Equal(t, "sh", entry.Session.Tool)
	require.NotEqual(t, cmd.Process.Pid, entry.Session.PID)
	require.NotContains(t, sh.Output(), "private-argument")
	require.False(t, entry.CanRemove)
	require.False(t, entry.CanDetach)

	require.NoError(t, writer.Close())
	require.Eventually(t, func() bool {
		r := session.Read(git.WorktreePath(path))
		return r != nil && r.State == session.Interrupted
	}, 10*time.Second, 20*time.Millisecond)
	sh.Run("wt prune").OutputContains("interrupted worktree session")
	sh.Run("sync")
	require.DirExists(t, path)
	sh.Run("wt remove demo")
	require.NoDirExists(t, path)
}

func TestWorktreeSessionInterruptedWithChanges(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir())
	sh.RunExpectError("wt run --name demo -- /bin/sh -c 'echo unfinished > pending.txt; kill -TERM $$'")
	path := sh.GetWorktreePath("demo")
	r := session.Read(git.WorktreePath(path))
	require.NotNil(t, r)
	require.Equal(t, session.Interrupted, r.State)
	require.Nil(t, r.ExitCode)
	sh.Run("sync").Run("wt prune").RunExpectError("wt remove demo").OutputContains("uncommitted changes")
	data, err := os.ReadFile(filepath.Join(path, "pending.txt"))
	require.NoError(t, err)
	require.Equal(t, "unfinished\n", string(data))
}
