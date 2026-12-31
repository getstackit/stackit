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
func startWorktreeSession(t *testing.T, sh *TestShell, options ...string) (*exec.Cmd, *os.File, string) {
	t.Helper()
	base := t.TempDir()
	sh.SetWorktreeBasePath(base)
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = writer.Close() })
	defer reader.Close()

	binary := testhelpers.GetSharedBinaryPath()
	require.NoError(t, testhelpers.GetBinaryError())
	args := append([]string{"--no-interactive", "wt", "run", "--name", "demo"}, options...)
	args = append(args, "--", "/bin/sh", "-c", "read answer || exit 0", "private-argument")
	cmd := exec.CommandContext(t.Context(), binary, args...)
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

	sh.Run("wt list").OutputContains("sh running")
	sh.Run("wt list --needs-attention").OutputContains("No worktrees need attention")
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
	sh.Run("sync")
	require.DirExists(t, path)

	require.NoError(t, writer.Close())
	require.Eventually(t, func() bool {
		r := session.Read(git.WorktreePath(path))
		return r != nil && r.State == session.Interrupted
	}, 10*time.Second, 20*time.Millisecond)
	sh.Run("wt list --needs-attention").OutputContains("sh interrupted")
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

func TestWorktreeSessionListing(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.Run("wt create ordinary")
	sh.Run("wt run --name success -- /bin/sh -c 'exit 0'")
	sh.Run("wt list --needs-attention --json")
	require.JSONEq(t, `{"Worktrees":[],"CurrentAnchor":""}`, sh.Output())

	sh.Run("wt run --name edited -- /bin/sh -c 'echo work > local.txt'")
	sh.RunExpectError("wt run --name failure -- /bin/sh -c 'exit 7'")
	sh.RunExpectError("wt run --name absent -- ./no-such-command")
	sibling := sh.InWorktree(sh.GetWorktreePath("ordinary"))
	sibling.Run("wt list").OutputContains("sh exited 0").OutputContains("sh exited 7").
		OutputContains("no-such-command failed to start")
	sibling.Run("wt list --needs-attention --json")
	var list struct {
		Worktrees []struct {
			Name    string         `json:"name"`
			Session session.Record `json:"session"`
			Dirty   bool           `json:"is_dirty"`
		}
	}
	require.NoError(t, json.Unmarshal([]byte(sibling.Output()), &list))
	names := make([]string, 0, len(list.Worktrees))
	for _, wt := range list.Worktrees {
		names = append(names, wt.Name)
		require.NotEmpty(t, wt.Session.ID)
		require.NotNil(t, wt.Session.EndedAt)
		switch wt.Name {
		case "edited":
			require.True(t, wt.Dirty)
			require.Equal(t, 0, *wt.Session.ExitCode)
		case "failure":
			require.Equal(t, 7, *wt.Session.ExitCode)
		case "absent":
			require.Equal(t, session.Failed, wt.Session.State)
			require.Nil(t, wt.Session.ExitCode)
		}
	}
	require.ElementsMatch(t, []string{"edited", "failure", "absent"}, names)
}

func TestWorktreeSessionUnreadable(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt run --name demo -- /bin/sh -c 'exit 0'")
	path := sh.GetWorktreePath("demo")
	file := filepath.Join(git.GetGitDir(path), "stackit-session.json")
	require.NoError(t, os.WriteFile(file, []byte("{"), 0o600))
	sh.Run("wt list --needs-attention").OutputContains("session unknown")
	sh.RunExpectError("wt remove demo --force").OutputContains("cannot verify worktree session")
	sh.Run("wt prune").OutputContains("cannot verify worktree session")
	sh.Run("sync")
	require.DirExists(t, path)
}

func TestAutomaticCleanupDuringSetup(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create setup")
	path := git.WorktreePath(sh.GetWorktreePath("setup"))
	writer, err := session.Begin(path, "worker")
	require.NoError(t, err)
	require.Equal(t, session.Starting, session.Read(path).State)
	sh.Run("sync")
	require.DirExists(t, path.String())
	require.NoError(t, writer.Finish(nil))
	sh.Run("sync")
	require.NoDirExists(t, path.String())
}

func TestAutomaticCleanupWithDraft(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create draft")
	path := sh.GetWorktreePath("draft")
	sh.InWorktree(path).WriteUnstaged("draft.txt", "unfinished")
	sh.Run("sync")
	file := filepath.Join(path, "draft.txt")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "unfinished", string(data))
	require.NoError(t, os.Remove(file))
	sh.Run("sync")
	require.NoDirExists(t, path)
}
