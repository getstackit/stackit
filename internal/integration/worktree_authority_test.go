package integration

import (
	"strings"
	"testing"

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
