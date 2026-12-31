package engine

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func TestWorktreeBaseCycle(t *testing.T) {
	t.Parallel()
	s := NewStackSnapshot("main", "", []BranchSnapshot{
		{Name: "main"},
		{Name: "one", Parent: "main", BranchType: git.BranchTypeWorktreeAnchor},
		{Name: "api", Parent: "one"},
		{Name: "two", Parent: "main", BranchType: git.BranchTypeWorktreeAnchor, WorktreeBase: "api"},
		{Name: "ui", Parent: "two"},
	}, SortStrategyAlphabetical)
	require.ErrorContains(t, s.validateWorktreeBase("one", "ui"), "cycle")
	require.NoError(t, s.validateWorktreeBase("three", "ui"))
	require.Error(t, s.validateWorktreeBase("three", "two"))
	require.Error(t, s.validateWorktreeBase("three", "bad"))
}
