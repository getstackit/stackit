package git_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

type checkoutInspection struct {
	git.Runner
	holders git.WorktreeList
}

func (r checkoutInspection) ListWorktrees(context.Context) (git.WorktreeList, error) {
	return r.holders, nil
}
func (checkoutInspection) WorktreeHasTrackedChanges(context.Context, git.WorktreePath) (bool, error) {
	return false, nil
}
func (checkoutInspection) GetUntrackedFilesIn(context.Context, git.WorktreePath) ([]string, error) {
	return []string{"draft.txt"}, nil
}
func (checkoutInspection) TreeContainsAnyPath(_ context.Context, rev string, _ []string) (bool, bool) {
	return rev == "final", true
}

func TestRestackCheckoutsRequiresSafeFinalTree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	g := checkoutInspection{holders: git.WorktreeList{{Branch: "feature", Path: "/first"}}}
	store := git.NewMetadataStore(g)
	update := git.RestackUpdate{
		Move:     git.BranchRefUpdate{Branch: "feature", ExpectedOld: "old", NewRevision: "final"},
		Metadata: git.NewMeta(),
	}
	// The runner has no write implementation. Even preparing a blob here
	// would panic, so each refusal must precede all writes.
	var missing git.RestackCheckouts
	require.ErrorContains(t, missing.Commit(ctx, store, update), "without inspecting")
	checked, err := git.InspectRestackCheckouts(ctx, g)
	require.NoError(t, err)
	require.Empty(t, checked.CheckIncoming(ctx, "feature", "base"))
	require.ErrorContains(t, checked.Commit(ctx, store, update), "would overwrite")
	require.Contains(t, checked.HoldReason("feature"), "/first")

	g.holders = append(g.holders, git.Worktree{Branch: "feature", Path: "/second"})
	duplicate, err := git.InspectRestackCheckouts(ctx, g)
	require.NoError(t, err)
	require.ErrorContains(t, duplicate.Commit(ctx, store, update), "multiple worktrees")
}
