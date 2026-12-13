package worktree

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/worktree"
)

func TestOpenChoices(t *testing.T) {
	t.Parallel()
	choices := openChoices([]worktree.Entry{
		{Name: "missing", AnchorBranch: "gone"},
		{Name: "cart", AnchorBranch: "hidden/cart", Path: "/repo/cart", StackSize: 1, CurrentBranch: "api", Lifecycle: worktree.WorktreeLifecycle{Presence: worktree.WorktreePresent, Changes: worktree.WorktreeChangesDirty, Registration: worktree.RegistrationStateOK}},
	})
	require.Len(t, choices, 1)
	require.Equal(t, "hidden/cart", choices[0].Value)
	require.Equal(t, "/repo/cart", choices[0].Detail)
	require.Equal(t, "cart · 1 branch · modified · api", choices[0].Display)
}
