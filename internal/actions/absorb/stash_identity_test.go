package absorb

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestAbsorbStashIdentity(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"push", "replace", "legacy"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a")
			s.Checkout("a")
			stageFile(t, s, "a_test.txt", "selected")
			ctx := t.Context()
			if kind == "legacy" {
				marker := fmt.Sprintf("stackit-absorb-temp %x a", sha256.Sum256([]byte(git.GetGitDir(s.Engine.RepoRoot()))))
				s.RunGit("stash", "push", "-u", "-m", marker)
			} else {
				_, err := s.Engine.SaveAbsorb(ctx, "a", "")
				require.NoError(t, err)
				require.Empty(t, gitOutput(t, s, "stash", "list"))
			}
			saved, err := s.Engine.PendingAbsorb(ctx)
			require.NoError(t, err)
			require.NotEmpty(t, saved.SHA)
			require.Equal(t, kind == "legacy", saved.Legacy)
			peer := filepath.Join(t.TempDir(), "peer")
			s.RunGit("worktree", "add", "--detach", peer, "HEAD")
			require.NoError(t, os.WriteFile(filepath.Join(peer, "other"), []byte("unrelated"), 0600))
			s.RunGit("-C", peer, "stash", "push", "-u", "-m", "peer")
			list := gitOutput(t, s, "stash", "list", "--format=%H")
			if kind == "replace" {
				ref := gitOutput(t, s, "for-each-ref", "--format=%(refname)", "refs/stackit/absorb/")
				s.RunGit("update-ref", ref, "refs/stash")
				require.Error(t, s.Engine.RestoreAbsorb(ctx, saved, nil))
				require.Equal(t, list, gitOutput(t, s, "rev-parse", ref))
			} else {
				require.NoError(t, Abort(ctx, deps(s)))
				require.Empty(t, gitOutput(t, s, "for-each-ref", "refs/stackit/absorb/"))
			}
			require.Equal(t, "selected", gitOutput(t, s, "show", ":a_test.txt"))
			require.Equal(t, list, gitOutput(t, s, "stash", "list", "--format=%H"))
		})
	}
}
