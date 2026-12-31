package integration

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/worktree"
)

func TestWorktreeWait(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	cmd, write, _ := startWorktreeSession(t, sh, "--scope", "group")
	sh.Run("wt run --scope group --name docs -- true")
	sh.Run("wt run --scope other --name unrelated -- true")
	sh.Run("wt list --scope group --json").OutputContains("demo").OutputNotContains("unrelated")
	sh.RunExpectError("wt wait --scope group --timeout 10ms --json").OutputContains("timeout")
	require.NoError(t, write.Close())
	require.NoError(t, cmd.Wait())
	sh.Run("wt wait --scope group --timeout 5s --conflicts --json")
	var r worktree.WaitReport
	require.NoError(t, json.Unmarshal([]byte(sh.Output()), &r))
	require.Equal(t, "completed", r.Status)
	require.Len(t, r.Worktrees, 2)
	require.Equal(t, 1, r.Conflicts.Independent)
	sh.Run("wt conflicts --scope group --json").OutputContains(`"independent_pairs":1`)
	sh.RunExpectError("wt run --scope group --name interrupted -- false")
	sh.RunExpectError("wt wait --scope group --json").OutputContains("attention")
	sh.RunExpectError("wt wait --scope unknown")
}
