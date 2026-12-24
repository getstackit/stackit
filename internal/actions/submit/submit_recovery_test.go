package submit

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestSubmitParentMergedIntoChild(t *testing.T) {
	s := scenario.NewRemoteScenario(t).WithStack(map[string]string{"parent": "main", "child": "parent"})
	ctx := t.Context()
	run := func(args ...string) string {
		t.Helper()
		out, err := s.Git.Run(ctx, args...)
		require.NoError(t, err)
		return out
	}
	run("checkout", "parent")
	s.CommitChange("later", "advance parent")
	run("checkout", "child")
	run("merge", "--no-edit", "parent")
	head := run("rev-parse", "child")
	require.Equal(t, run("rev-parse", "parent"), run("rev-parse", "child^2"))
	s.Rebuild()
	snap := s.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	h := newSubmission(nil)
	kept, err := h.validateBaseRevisions(ctx, []string{"parent", "child"}, s.Engine, snap, s.Context.Output)
	require.NoError(t, err)
	require.Equal(t, []string{"parent"}, kept)
	require.Equal(t, "skipped", h.branch("child").Status)
	require.Contains(t, h.branch("child").SkipReason, "stackit track 'child' --parent 'parent' --no-interactive")
	h.finishBranch("parent", nil, "", nil)
	require.Equal(t, []string{"parent"}, h.result.Submitted())
	require.Equal(t, "skipped", h.branch("child").Status)
	b, ok := snap.Branch("child")
	require.True(t, ok)
	bad := b
	bad.ParentBranchRevision = head
	require.False(t, canRefreshParent(ctx, s.Engine, bad, "parent"))
	require.NoError(t, s.Engine.TrackBranch(ctx, "child", "parent"))
	require.True(t, s.Engine.IsUpToDate(ctx, s.Engine.GetBranch("child")))
	require.Equal(t, head, run("rev-parse", "child"))
	run("checkout", "parent")
	run("commit", "--amend", "-m", "rewritten parent absent from child")
	s.Rebuild()
	require.False(t, canRefreshParent(ctx, s.Engine, b, "parent"))
}
