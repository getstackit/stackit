package git_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

// Both clients have already passed preflight. Submit their writes in TLC's
// order so the loser has to be rejected by the ref transaction itself.
func TestCompetingWorktreeRegistrations(t *testing.T) {
	t.Parallel()
	for _, shared := range []string{"anchor", "path"} {
		t.Run(shared, func(t *testing.T) {
			t.Parallel()
			scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
			ctx := t.Context()
			r := git.NewRunnerWithPath(scene.Repo.Dir, nil)
			base := t.TempDir()
			red := &git.WorktreeMeta{Name: "red", AnchorBranch: "red", Path: git.WorktreePath(filepath.Join(base, "red"))}
			blue := &git.WorktreeMeta{Name: "blue", AnchorBranch: "red", Path: git.WorktreePath(filepath.Join(base, "blue"))}
			if shared == "path" {
				alias := filepath.Join(t.TempDir(), "alias")
				require.NoError(t, os.Symlink(base, alias))
				blue.AnchorBranch = "blue"
				blue.Path = git.WorktreePath(filepath.Join(alias, "red"))
			}

			refs := func() string {
				t.Helper()
				out, err := r.Run(ctx, "for-each-ref", "--format=%(refname) %(objectname)", git.WorktreeRefPrefix, git.WorktreePathRefPrefix)
				require.NoError(t, err)
				return strings.TrimSpace(out)
			}
			publish := func(meta *git.WorktreeMeta) {
				t.Helper()
				require.NoError(t, r.WriteWorktreeMeta(ctx, meta.AnchorBranch, meta))
				got, err := r.ReadWorktreeMeta(ctx, meta.AnchorBranch)
				require.NoError(t, err)
				require.Equal(t, meta, got)
				fields := strings.Fields(refs())
				require.Len(t, fields, 4)
				require.True(t, strings.HasPrefix(fields[0], git.WorktreePathRefPrefix))
				require.Equal(t, git.WorktreeRefName(meta.AnchorBranch), fields[2])
				require.Equal(t, fields[1], fields[3])
				t.Logf("worktree-event publish-%s", got.Name)
			}
			release := func(meta *git.WorktreeMeta) {
				t.Helper()
				require.NoError(t, r.DeleteWorktreeMeta(ctx, meta.AnchorBranch))
				require.Empty(t, refs())
				t.Logf("worktree-event release-%s", meta.Name)
			}

			publish(red)
			before := refs()
			require.Error(t, r.WriteWorktreeMeta(ctx, blue.AnchorBranch, blue))
			require.Equal(t, before, refs())
			t.Logf("worktree-event reject-%s", blue.Name)
			release(red)
			t.Logf("worktree-event retry-%s", blue.Name)
			publish(blue)
			release(blue)
		})
	}
}
