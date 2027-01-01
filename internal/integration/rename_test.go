package integration

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenameBasic(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.Write("a", "content a").Run("create branch-a -m 'feat: a'")
	sh.OnBranch("branch-a")

	sh.Run("rename branch-b")
	sh.OnBranch("branch-b")
	sh.HasBranches("main", "branch-b")
	sh.Run("info").OutputContains("Parent: main")
}

func TestRenameWithChildren(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.Write("a", "content a").Run("create branch-a -m 'feat: a'")
	sh.Write("b", "content b").Run("create branch-b -m 'feat: b'")
	sh.Checkout("branch-a")

	sh.Run("rename branch-a-new")
	sh.OnBranch("branch-a-new")

	sh.Checkout("branch-b")
	sh.Run("info").OutputContains("Parent: branch-a-new")
}

func TestRenameWithPR(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.Write("a", "content a").Run("create branch-a -m 'feat: a'")

	// Manually set PR metadata
	prNumber := 123
	meta := map[string]any{
		"parentBranchName": "main",
		"prInfo": map[string]any{
			"number": prNumber,
			"url":    "https://github.com/owner/repo/pull/123",
		},
	}
	jsonData, _ := json.Marshal(meta)

	// Create blob
	cmd := exec.Command("git", "hash-object", "-w", "--stdin")
	cmd.Dir = sh.Dir()
	cmd.Stdin = strings.NewReader(string(jsonData))
	shaBytes, err := cmd.Output()
	require.NoError(t, err)
	sha := strings.TrimSpace(string(shaBytes))

	// Update ref
	sh.Git(fmt.Sprintf("update-ref refs/stackit/metadata/branch-a %s", sha))

	// Attempt rename without force - should fail
	sh.RunExpectError("rename branch-a-new").OutputContains("associated with PR #123").OutputContains("Use --force to proceed")

	// Rename with force - should succeed and clear PR info
	sh.Run("rename branch-a-new --force")
	sh.OnBranch("branch-a-new")
	sh.Run("info").OutputNotContains("PR #123")
}

func TestRenameForceUndoRestoresPRAssociation(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.Write("a", "content a").Run("create branch-a -m 'feat: a'")
	sh.SetPrMetadata("branch-a", PRMetadata{Number: 123, State: "OPEN", URL: "https://github.com/owner/repo/pull/123"})

	// --force clears the PR association before renaming. The undo snapshot
	// must be taken before that metadata write, or undo restores the branch
	// without its PR.
	sh.Run("rename branch-a-new --force")
	sh.Run("undo --snapshot " + sh.GetLatestSnapshotID() + " --yes")
	sh.OnBranch("branch-a")

	sh.RunExpectError("rename branch-a-other").OutputContains("associated with PR #123")
}

func TestUndoPrefixRename(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]string{{"feat", "feat/one"}, {"feat/one", "feat"}} {
		t.Run(pair[0], func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			oldName, newName := pair[0], pair[1]
			sh.Write("a", "content").Run("create " + oldName + " -m original")
			before := sh.revParse("HEAD")
			sh.Write("b", "more").Run("create child -m child").Checkout(oldName)
			sh.Run("rename " + newName).OnBranch(newName)
			sh.Run("undo -y").OnBranch(oldName)
			require.Equal(t, before, sh.revParse("HEAD"))
			sh.ExpectBranchParent(oldName, "main").ExpectBranchParent("child", oldName)
			require.Empty(t, sh.gitStatus())
		})
	}
}
