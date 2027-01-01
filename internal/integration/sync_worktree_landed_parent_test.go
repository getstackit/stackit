package integration

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSyncRestackWorktreeAfterParentLands(t *testing.T) {
	t.Parallel()

	const squashWithEdits matrixMergeStrategy = "squash-with-edits"
	for _, strategy := range []matrixMergeStrategy{matrixMergeCommit, matrixSquash, matrixRebase, squashWithEdits} {
		t.Run(string(strategy), func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t, WithRemote())
			sh.SetWorktreeBasePath(t.TempDir())
			sh.Run("worktree create feature")
			anchor := findWorktreeAnchor(t, sh)
			wt := sh.InWorktree(sh.GetWorktreePath("feature"))
			wt.WriteFile("shared.txt", "first version\n").
				Run("create parent -m 'Add shared file'")
			wt.WriteFile("shared.txt", "first version\nsecond line\n").
				Run("modify -a -c -m 'Extend shared file'")
			wt.WriteFile("child.txt", "child work\n").
				Run("create child -m 'Add child work'")

			base := sh.revParse("main")
			switch strategy {
			case matrixMergeCommit:
				sh.Git("merge --no-ff -m 'Merge parent' parent")
			case matrixSquash, squashWithEdits:
				sh.Git("merge --squash parent")
				if strategy == squashWithEdits {
					// A maintainer's edit in the squash invalidates both patch matches.
					sh.WriteFile("shared.txt", "resolved during squash\n").Git("add shared.txt")
				}
				sh.Git("commit -m 'Squash parent'")
			case matrixRebase:
				// The trailer ensures that the replay creates new commit IDs.
				sh.Git("cherry-pick -x main..parent")
			}

			// Replaying the old parent commits conflicts with a later edit on trunk.
			sh.WriteFile("shared.txt", "edited on trunk\n").
				Git("add shared.txt").Git("commit -m 'Edit shared file on trunk'").
				Git("push origin main").Git("reset --hard "+base).
				SetPrState("parent", "MERGED")

			if strategy == squashWithEdits {
				// Cleanup and restack can run in different processes.
				wt.Run("sync --no-restack")
				sh.HasBranches("main", "child")
				wt.Run("restack").OutputNotContains("conflict")
			} else {
				wt.Run("sync --restack").OutputNotContains("conflict")
			}

			sh.HasBranches("main", "child").CommitCount("main", "child", 1)
			trunkRev := sh.revParse("main")
			require.Equal(t, trunkRev, sh.revParse("child^"))
			require.Equal(t, trunkRev, sh.revParse(anchor))
			require.Equal(t, trunkRev, recordedParentRev(t, sh, "child"))
			parent := sh.readBranchMeta("child").ParentBranchName
			require.NotNil(t, parent)
			require.Equal(t, anchor, *parent)
			wt.OnBranch("child").Git("diff --name-only main..child")
			require.Equal(t, "child.txt", strings.TrimSpace(wt.Output()))
			wt.Git("status --porcelain")
			require.Empty(t, wt.Output())
		})
	}
}

func TestSyncRestackWorktreeWithStaleRecordedParent(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir())
	sh.Run("worktree create feature")
	wt := sh.InWorktree(sh.GetWorktreePath("feature"))
	wt.WriteFile("child.txt", "child work\n").Run("create child -m 'Add child work'")
	initialRev := sh.revParse("main")

	// An external rebase can leave the recorded revision behind the branch's
	// actual fork from trunk. Replaying that shared commit would conflict.
	AdvanceMain(sh, "shared.txt")
	wt.Git("rebase main")
	require.Equal(t, initialRev, recordedParentRev(t, sh, "child"))
	sh.WriteFile("shared.txt", "edited on trunk\n").
		Git("add shared.txt").Git("commit -m 'Edit shared file on trunk'").Git("push origin main")

	wt.Run("sync --restack").OutputNotContains("conflict")
	sh.CommitCount("main", "child", 1)
	require.Equal(t, sh.revParse("main"), sh.revParse("child^"))
	require.Equal(t, sh.revParse("main"), recordedParentRev(t, sh, "child"))
}
