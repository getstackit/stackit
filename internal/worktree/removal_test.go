package worktree

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestRemovalPolicyDiscardsChanges(t *testing.T) {
	t.Parallel()

	require.False(t, RemovalRespectChanges.DiscardsChanges())
	require.True(t, RemovalDiscardChanges.DiscardsChanges())
}

func TestRemovePath_MissingPathDoesNotFail(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.WithInitialCommit()

	removed, err := RemovePath(t.Context(), s.Engine, engine.WorktreePath(filepath.Join(t.TempDir(), "missing")), RemovalRespectChanges)
	require.NoError(t, err)
	require.False(t, removed)
}

func TestIgnoredEntries(t *testing.T) {
	t.Parallel()
	require.Equal(t, `".gocache/", ".golangci-cache/"`, ignoredEntries([]string{".gocache/a", ".gocache/b", ".golangci-cache/c"}))
	require.Equal(t, `".env", "a\nb", "build/", …`, ignoredEntries([]string{".env", "a\nb", "build/output", "other"}))
}
