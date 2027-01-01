package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
)

func TestSyncRetiresAnchorAfterRewrittenLanding(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"squash", "rebase", "unverified", "ref locked"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t, WithRemote())
			sh.SetWorktreeBasePath(t.TempDir()).Run("worktree create feature")
			anchor := findWorktreeAnchor(t, sh)
			path := sh.GetWorktreePath("feature")
			wt := sh.InWorktree(path)
			wt.Commit("anchor.txt", "Commit on anchor")
			tip := sh.revParse(anchor)
			wt.WriteFile("child.txt", "child content").Run("create child -m 'Create child'")
			child := sh.revParse("child")
			base := sh.revParse("main")
			switch name {
			case "rebase":
				sh.Git("cherry-pick -x main..child")
			case "unverified":
				// The PR status can refer to a different tip or target.
				sh.Commit("trunk.txt", "Unrelated commit")
			default:
				sh.Git("merge --squash child").Git("commit -m 'Squash child'")
			}
			sh.Git("push origin main").Git("reset --hard "+base).SetPrState("child", "MERGED")

			recoveryRef := engine.WorktreeAnchorRecoveryRef(anchor, tip)
			if name == "ref locked" {
				lock := filepath.Join(sh.Dir(), ".git", recoveryRef+".lock")
				require.NoError(t, os.MkdirAll(filepath.Dir(lock), 0o755))
				require.NoError(t, os.WriteFile(lock, nil, 0o600))
				sh.Run("sync --no-restack").OutputContains("Worktree cleanup")
				require.DirExists(t, path)
				require.Equal(t, child, sh.revParse("child"))
				require.Equal(t, tip, sh.revParse(anchor))
				require.NoError(t, os.Remove(lock))
			}

			if name == "unverified" {
				sh.Run("sync --no-restack").OutputContains("git branch <name>")
				wt.OnBranch("child")
				require.Equal(t, child, sh.revParse("child"))
				require.Equal(t, tip, sh.revParse(anchor))
				sh.HasBranches("main", "child")
				sh.Git("for-each-ref --format='%(objectname)' " + recoveryRef)
				require.Empty(t, sh.Output())

				sh.Git("branch rescue " + tip)
				sh.Run("sync --no-restack").HasBranches("main", "rescue")
				require.NoDirExists(t, path)
				require.Equal(t, tip, sh.revParse("rescue"))
				return
			}

			sh.Run("sync --no-restack").OutputNotContains("Worktree cleanup:")
			require.NoDirExists(t, path)
			require.Equal(t, tip, sh.revParse(recoveryRef))
			sh.Git("for-each-ref --format='%(objectname)' refs/heads/" + anchor)
			require.Empty(t, sh.Output())
			sh.HasBranches("main")
			sh.Run("worktree list").OutputNotContains(path)
			sh.Run("sync --no-restack").OutputNotContains("Worktree cleanup:")
		})
	}
}

func TestRemoveAnchorAfterInterruptedSyncCleanup(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir()).Run("worktree create feature")
	anchor := findWorktreeAnchor(t, sh)
	path := sh.GetWorktreePath("feature")
	wt := sh.InWorktree(path)
	wt.Commit("anchor.txt", "Commit on anchor")
	tip := sh.revParse(anchor)
	wt.WriteFile("child.txt", "child content").Run("create child -m 'Create child'")
	base := sh.revParse("main")
	sh.Git("merge --squash child").Git("commit -m 'Squash child'").
		Git("push origin main").Git("reset --hard "+base).SetPrState("child", "MERGED")

	// Stop after branch cleanup to reproduce an interrupted sync. The
	// explicit worktree command must honor the same durable protection.
	sh.Git("config stackit.worktree.autoClean false").Run("sync --no-restack")
	require.NoDirExists(t, path)
	recoveryRef := engine.WorktreeAnchorRecoveryRef(anchor, tip)
	require.Equal(t, tip, sh.revParse(recoveryRef))
	sh.Run("worktree remove feature --force").OutputContains("Removed worktree")
	sh.Git("for-each-ref --format='%(objectname)' refs/heads/" + anchor)
	require.Empty(t, sh.Output())
	require.Equal(t, tip, sh.revParse(recoveryRef))
}
