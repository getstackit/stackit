package integration

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/session"
)

func TestWorktreeClaim(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.RunExpectError("wt run --name stale --task T42 -- /bin/sh -c 'echo unfinished > file; exit 1'")
	sh.Run("wt list --abandoned").OutputContains("stale")
	path := git.WorktreePath(sh.GetWorktreePath("stale"))
	old := session.Read(path)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := session.Claim(path, session.ClaimOptions{Tool: "worker", PID: os.Getpid()})
			results <- err
		}()
	}
	require.NotEqual(t, <-results == nil, <-results == nil)
	now := session.Read(path)
	require.Equal(t, old.ID, now.PreviousID)
	cmd := "wt claim stale --pid " + strconv.Itoa(os.Getpid())
	sh.RunExpectError(cmd).OutputContains("active")
	sh.Run(cmd + " --renew " + now.ID + " --json")
	require.True(t, json.Valid([]byte(sh.Output())))
	sh.Run(cmd + " --release " + now.ID)
	sh.Run(cmd + " --agent second --json")
	sh.Run("wt inspect stale --json").OutputContains("T42").OutputContains("file")
	sh.RunExpectError(cmd + " --release " + now.ID)
}
