package demo

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDemoRunnerBranchIsolation(t *testing.T) {
	t.Parallel()
	first, second := NewDemoGitRunner(), NewDemoGitRunner()
	before, err := second.GetAllBranchNames(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, before)
	require.NoError(t, first.RenameBranch(t.Context(), before[0], "changed"))
	after, err := second.GetAllBranchNames(t.Context())
	require.NoError(t, err)
	require.Equal(t, before, after)
}
