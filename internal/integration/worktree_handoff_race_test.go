package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree"
	"github.com/getstackit/stackit/internal/worktree/session"
)

func TestCleanupAfterScan(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"branch", "detached", "ignored", "release", "renew"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.SetWorktreeBasePath(t.TempDir()).Run("wt create worker")
			path := git.WorktreePath(sh.GetWorktreePath("worker"))
			peer := sh.InWorktree(path.String())
			branch, err := peer.Scene().Repo.CurrentBranchName()
			require.NoError(t, err)
			ctx := t.Context()
			r := git.NewRunnerWithPath(sh.Dir(), nil)
			pid := os.Getpid()
			claim := func() string {
				t.Helper()
				record, err := session.Claim(path, session.ClaimOptions{PID: pid, Tool: "agent"})
				require.NoError(t, err)
				return record.ID
			}
			release := func(id string) {
				t.Helper()
				_, err := session.Claim(path, session.ClaimOptions{PID: pid, Release: id})
				require.NoError(t, err)
			}
			old := claim()
			release(old)
			require.NoError(t, worktree.CheckAutomaticRemoval(ctx, r, path))
			t.Log("worktree-event scanned")
			var restore func()
			switch change {
			case "ignored":
				exclude := filepath.Join(sh.Dir(), ".git", "info", "exclude")
				require.NoError(t, os.WriteFile(exclude, []byte(".env\n"), 0600))
				peer.WriteUnstaged(".env", "draft")
				restore = func() {
					name := filepath.Join(path.String(), ".env")
					data, err := os.ReadFile(name)
					require.NoError(t, err)
					require.Equal(t, "draft", string(data))
					require.NoError(t, os.Remove(name))
				}
			case "detached":
				peer.Git("checkout --detach HEAD").Git("commit --allow-empty -m detached")
				tip := peer.Git("rev-parse HEAD").Output()
				restore = func() {
					require.Equal(t, tip, peer.Git("rev-parse HEAD").Output())
					peer.Git("branch saved").Git("checkout " + branch)
				}
			case "branch":
				peer.Git("checkout -b new")
				restore = func() { peer.OnBranch("new").Git("checkout " + branch) }
			default:
				next := claim()
				require.NotEqual(t, old, next)
				require.Equal(t, old, session.Read(path).PreviousID)
				t.Log("worktree-event claimed")
				before := session.Read(path)
				opts := session.ClaimOptions{PID: pid, Release: old}
				if change == "renew" {
					opts.Renew, opts.Release = old, ""
				}
				_, err := session.Claim(path, opts)
				require.Error(t, err)
				require.Equal(t, before, session.Read(path))
				restore = func() { release(next) }
			}
			t.Logf("worktree-event %s", change)
			require.Error(t, worktree.RemoveAutomaticCheckout(ctx, r, path, branch, "main"))
			require.DirExists(t, path.String())
			t.Log("worktree-event held")
			restore()
			t.Log("worktree-event cleared")
			require.NoError(t, worktree.RemoveAutomaticCheckout(ctx, r, path, branch, "main"))
			require.NoDirExists(t, path.String())
			t.Log("worktree-event removed")
		})
	}
}
