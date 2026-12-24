package engine_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// A missing metadata ref reads as an empty record, so a read error means a
// record exists but could not be loaded. Writing an empty record in its place
// would erase the branch's parent, scope, lock, or frozen state.
func TestMetadataWritesPreserveUnreadableRecords(t *testing.T) {
	t.Parallel()

	const corrupt, healthy = "corrupt", "healthy"

	tests := []struct {
		name string
		ref  func(branch string) string
		// healthyMoves is set for batches that still update readable branches.
		healthyMoves bool
		write        func(t *testing.T, eng engine.Engine) error
	}{
		{
			name: "UpsertPrInfo",
			ref:  git.MetadataRefName,
			write: func(t *testing.T, eng engine.Engine) error {
				return eng.UpsertPrInfo(t.Context(), eng.GetBranch(corrupt), testhelpers.NewTestPrInfoWithTitle(1, "title"))
			},
		},
		{
			name:         "BatchUpsertPrInfo",
			ref:          git.MetadataRefName,
			healthyMoves: true,
			write: func(t *testing.T, eng engine.Engine) error {
				return eng.BatchUpsertPrInfo(t.Context(), map[string]*engine.PrInfo{
					corrupt: testhelpers.NewTestPrInfoWithTitle(1, "title"),
					healthy: testhelpers.NewTestPrInfoWithTitle(2, "title"),
				})
			},
		},
		{
			name: "SetStackID",
			ref:  git.MetadataRefName,
			write: func(t *testing.T, eng engine.Engine) error {
				return eng.SetStackID(t.Context(), engine.BranchesOf(eng.GetBranch(corrupt), eng.GetBranch(healthy)), "new-id")
			},
		},
		{
			name: "TrackBranchPastLandedParent",
			ref:  git.MetadataRefName,
			write: func(t *testing.T, eng engine.Engine) error {
				rev, err := eng.Trunk().Revision(t.Context())
				require.NoError(t, err)
				return eng.TrackBranchPastLandedParent(t.Context(), corrupt, "main", engine.PriorParent{Branch: "landed", Revision: rev})
			},
		},
		{
			name: "SetScopeAndMarkForUpdate",
			ref:  git.LocalMetadataRefName,
			write: func(t *testing.T, eng engine.Engine) error {
				return eng.SetScopeAndMarkForUpdate(t.Context(), eng.GetBranch(corrupt), engine.NewScope("scope"))
			},
		},
		{
			name:         "SetFrozen",
			ref:          git.LocalMetadataRefName,
			healthyMoves: true,
			write: func(t *testing.T, eng engine.Engine) error {
				result, err := eng.SetFrozen(t.Context(), engine.BranchesOf(eng.GetBranch(corrupt), eng.GetBranch(healthy)), engine.BranchFrozen)
				require.Equal(t, []string{healthy}, result.AffectedBranches)
				require.ErrorContains(t, result.Errors[corrupt], "unmarshal")
				return err
			},
		},
		{
			name:         "MarkBranchesForPRBodyUpdate",
			ref:          git.LocalMetadataRefName,
			healthyMoves: true,
			write: func(t *testing.T, eng engine.Engine) error {
				return eng.MarkBranchesForPRBodyUpdate(t.Context(), []string{corrupt, healthy})
			},
		},
		{
			name: "SetNavigationCommentID",
			ref:  git.LocalMetadataRefName,
			write: func(t *testing.T, eng engine.Engine) error {
				return eng.SetNavigationCommentID(t.Context(), eng.GetBranch(corrupt), 42)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
				WithStack(map[string]string{corrupt: "main", healthy: "main"})

			blobPath := filepath.Join(t.TempDir(), "meta")
			require.NoError(t, os.WriteFile(blobPath, []byte("not json"), 0o600))
			blobSHA, err := s.Scene.Repo.RunGitCommandAndGetOutput("hash-object", "-w", blobPath)
			require.NoError(t, err)
			s.RunGit("update-ref", tt.ref(corrupt), blobSHA)

			readRef := func(branch string) string {
				t.Helper()
				sha, err := s.Scene.Repo.RunGitCommandAndGetOutput("for-each-ref", "--format=%(objectname)", tt.ref(branch))
				require.NoError(t, err)
				return sha
			}
			healthyBefore := readRef(healthy)

			// A fresh engine reads the corrupt blob from Git, not the cache.
			eng, _ := newCountingEngine(t, s.Scene.Dir)
			require.Error(t, tt.write(t, eng))

			require.Equal(t, blobSHA, readRef(corrupt), "the unreadable record must not be replaced")
			require.Equal(t, tt.healthyMoves, healthyBefore != readRef(healthy))
		})
	}
}
