package engine_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// A remote that rewrote a branch to identical content (GitHub rebasing a
// native Stack after a merge) is safe to push over; one whose content changed
// is not. Only the former is reported, with the exact tip that was compared.
func TestRemoteTipsWithSameTree(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{"same": "main", "changed": "main", "unpushed": "main"})
	repo := s.Scene.Repo
	_, err := repo.CreateBareRemote("origin")
	require.NoError(t, err)
	require.NoError(t, repo.PushBranch("origin", "same"))
	require.NoError(t, repo.PushBranch("origin", "changed"))

	git := func(args ...string) string {
		t.Helper()
		out, err := repo.RunGitCommandAndGetOutput(args...)
		require.NoError(t, err)
		return strings.TrimSpace(out)
	}

	// Rewrite "same" on the remote: same tree and parent, new commit.
	rewritten := git("commit-tree", "same^{tree}", "-p", "same^", "-m", "rebased by GitHub")
	git("push", "--force", "origin", rewritten+":refs/heads/same")

	// Change the content of "changed" on the remote.
	changedTree := git("commit-tree", "main^{tree}", "-p", "changed", "-m", "someone else's work")
	git("push", "--force", "origin", changedTree+":refs/heads/changed")

	got := s.Engine.RemoteTipsWithSameTree(t.Context(), "origin", []string{"same", "changed", "unpushed"})
	require.Equal(t, map[string]string{"same": rewritten}, got)
}
