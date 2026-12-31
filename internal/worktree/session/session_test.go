package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func checkout(t *testing.T) git.WorktreePath {
	t.Helper()
	dir := t.TempDir()
	admin := filepath.Join(t.TempDir(), "worktrees", "demo")
	require.NoError(t, os.MkdirAll(admin, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+admin+"\n"), 0o600))
	return git.WorktreePath(dir)
}

func TestSessionLifecycle(t *testing.T) {
	t.Parallel()
	path := checkout(t)
	require.Nil(t, Read(path))
	w, err := Begin(path, filepath.Join("private", "tool"))
	require.NoError(t, err)
	initial := Read(path)
	require.Equal(t, Starting, initial.State)
	require.Equal(t, "tool", initial.Tool)
	require.NotEmpty(t, initial.ID)
	require.Positive(t, initial.ProcessStartMS)
	require.NoError(t, w.Started(osProcess(t)))
	r := Read(path)
	require.Equal(t, Running, r.State)
	require.Equal(t, initial.ID, r.ID)
	require.Equal(t, os.Getpid(), r.PID)
	require.Nil(t, r.ExitCode)

	cmd := exec.CommandContext(t.Context(), "git", "--version")
	require.NoError(t, cmd.Run())
	require.NoError(t, w.Finish(cmd.ProcessState))
	r = Read(path)
	require.Equal(t, Exited, r.State)
	require.NotNil(t, r.EndedAt)
	require.Equal(t, 0, *r.ExitCode)
}

func osProcess(t *testing.T) *os.Process {
	t.Helper()
	p, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Release() })
	return p
}

func TestUnverifiedSession(t *testing.T) {
	t.Parallel()
	path := checkout(t)
	w, err := Begin(path, "tool")
	require.NoError(t, err)
	w.record.ProcessStartMS--
	require.NoError(t, w.save())
	require.Equal(t, Interrupted, Read(path).State, "a reused PID cannot establish ownership")
	w.record.ProcessStartMS = 0
	require.NoError(t, w.save())
	require.Equal(t, Unknown, Read(path).State)
	require.NoError(t, w.Finish(nil))
	require.Equal(t, Failed, Read(path).State)
	require.NoError(t, os.WriteFile(w.path, []byte("{"), 0o600))
	require.Equal(t, Unknown, Read(path).State)
}
