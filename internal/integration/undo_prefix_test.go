package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

func TestRollbackAfterPrefixRename(t *testing.T) {
	t.Parallel()
	for _, names := range [][2]string{{"feat", "feat/one"}, {"feat/one", "feat"}} {
		t.Run(names[0], func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("feature.txt", "feature\n").Run("create " + names[0] + " -m feat")
			sh.WriteFile("shared.txt", "parent\n").Run("create child -m child")
			sh.WriteFile("shared.txt", "child\n").Run("create grandchild -m grandchild")
			sh.Checkout(names[0]).Run("rename " + names[1]).Checkout("child")
			sh.ExpectBranchParent("child", names[1])
			// The old metadata ref still exists and prevents Git from
			// creating the prefix or descendant ref for the new name.
			oldMeta := sh.revParse("refs/stackit/metadata/" + names[0])
			child := sh.revParse("child")
			grandchild := sh.revParse("grandchild")

			sh.WriteUnstaged("note", "draft\n").Run("modify -a").Run("undo -y").OnBranch("child")
			require.Equal(t, child, sh.revParse("child"))
			require.Equal(t, grandchild, sh.revParse("grandchild"))
			require.Equal(t, "draft\n", sh.fileContent("note"))
			require.NoError(t, os.Remove(filepath.Join(sh.Dir(), "note")))

			sh.WriteUnstaged("shared.txt", "conflict\n").RunExpectError("modify -a").OutputContains("Conflicted files")
			sh.Run("abort --force").OnBranch("child")
			require.Equal(t, child, sh.revParse("child"))
			require.Equal(t, grandchild, sh.revParse("grandchild"))
			require.Equal(t, oldMeta, sh.revParse("refs/stackit/metadata/"+names[0]))
			require.Equal(t, "conflict\n", sh.fileContent("shared.txt"))
		})
	}
}

func TestAbortRefPreflight(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.WriteFile("shared.txt", "parent\n").Run("create a -m a")
	sh.WriteFile("shared.txt", "child\n").Run("create b -m b")
	sh.Checkout("a")
	original := sh.revParse("a")
	sh.WriteUnstaged("shared.txt", "conflict\n").RunExpectError("modify -a").OutputContains("Conflicted files")
	amended := sh.revParse("a")
	head := sh.revParse("HEAD")
	state, err := config.GetContinuationState(sh.Dir())
	require.NoError(t, err)

	// A Git writer can hold a ref lock without changing its visible value.
	// The snapshot inspection still passes, but Git cannot publish the refs.
	lock := filepath.Join(sh.Dir(), ".git", "refs", "heads", "a.lock")
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	sh.RunExpectError("abort --force").OutputContains("rebase left in progress").OutputContains("cannot lock ref").OutputNotContains("Aborting rebase")
	require.DirExists(t, filepath.Join(sh.Dir(), ".git", "rebase-merge"))
	require.Equal(t, head, sh.revParse("HEAD"))
	require.Equal(t, amended, sh.revParse("a"))
	pending, err := config.GetContinuationState(sh.Dir())
	require.NoError(t, err)
	require.Equal(t, state.SnapshotID, pending.SnapshotID)
	require.False(t, pending.RollbackPending)

	require.NoError(t, os.Remove(lock))
	sh.Run("abort --force").OnBranch("a")
	require.Equal(t, original, sh.revParse("a"))
	require.Equal(t, "conflict\n", sh.fileContent("shared.txt"))
	require.Equal(t, "M shared.txt", sh.gitStatus())
}
