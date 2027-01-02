package git_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

func TestSplitSelectionIdentity(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"push", "replace", "missing"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
			r := git.NewRunnerWithPath(scene.Dir, nil)
			ctx := t.Context()
			run := func(args ...string) string {
				t.Helper()
				out, err := r.Run(ctx, args...)
				require.NoError(t, err)
				return out
			}
			other := filepath.Join(t.TempDir(), "peer")
			run("worktree", "add", "--detach", other, "HEAD")
			file := filepath.Join(scene.Dir, "selected")
			require.NoError(t, os.WriteFile(file, []byte("selection"), 0600))
			run("add", "selected")
			saved, err := r.SaveSplit(ctx, "fixture")
			require.NoError(t, err)
			require.NoFileExists(t, file)
			require.Empty(t, run("stash", "list"))
			require.NoError(t, os.WriteFile(filepath.Join(other, "peer.txt"), []byte("peer"), 0600))
			run("-C", other, "stash", "push", "-u", "-m", "peer")
			peer := run("rev-parse", "refs/stash")
			require.NoError(t, r.RestoreSplit(ctx, saved))
			// Simulate interruption after apply. A fresh reader can still
			// recover the selection even if the worktree is discarded.
			require.Equal(t, "selection", run("show", saved.Ref+":selected"))
			run("add", "selected")
			run("commit", "-m", "publish selection")
			switch change {
			case "replace":
				run("update-ref", saved.Ref, peer)
			case "missing":
				run("update-ref", "-d", saved.Ref)
			}
			err = r.FinishSplit(ctx, saved)
			if change == "push" {
				require.NoError(t, err)
				require.Empty(t, run("for-each-ref", saved.Ref))
			} else {
				require.Error(t, err)
				if change == "replace" {
					require.Equal(t, peer, run("rev-parse", saved.Ref))
				}
			}
			require.Equal(t, peer, run("rev-parse", "refs/stash"))
			require.NoFileExists(t, filepath.Join(scene.Dir, "peer.txt"))
			got, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, "selection", string(got))
		})
	}
}
