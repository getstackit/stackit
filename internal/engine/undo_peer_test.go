package engine_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// A peer can still own a branch after its HEAD detaches, even on a retry
// after undo correctly refused to overwrite its checked-out tip.
func TestUndoPeerOperation(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"merge", "apply", "update", "bisect", "unrelated"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
			s.WithInitialCommit().CreateBranch("peer").CommitChange("shared", "peer").Checkout("main")
			path := filepath.Join(t.TempDir(), "sibling")
			s.RunGit("worktree", "add", path, "peer")
			require.NoError(t, s.Engine.TakeSnapshot(ctx, snapshotOpts("modify")))
			id := s.Engine.LastSnapshotID()
			s.CommitChange("shared", "local")
			peer := func(args ...string) {
				t.Helper()
				s.RunGit(append([]string{"-C", path}, args...)...)
			}
			if op == "apply" {
				peer("checkout", "-b", "later")
			}
			if op != "unrelated" {
				peer("commit", "--allow-empty", "-m", "independent")
				require.ErrorContains(t, s.Engine.RestoreSnapshot(ctx, id), "another worktree")
			}
			if op == "bisect" {
				peer("bisect", "start", "HEAD", "HEAD~2")
			} else {
				mode := "--merge"
				switch op {
				case "apply":
					mode = "--apply"
				case "update":
					version, err := s.Git.GitVersion(ctx)
					require.NoError(t, err)
					if !version.AtLeast(git.Version{Major: 2, Minor: 38}) {
						t.Skip("git rebase --update-refs requires Git 2.38")
					}
					peer("checkout", "--detach")
					peer("commit", "--allow-empty", "-m", "detached")
					mode = "--update-refs"
				}
				_, err := s.Git.Run(ctx, "-C", path, "rebase", mode, "main")
				require.Error(t, err)
				peer("rev-parse", "--verify", "REBASE_HEAD")
			}
			draft := filepath.Join(path, "draft")
			require.NoError(t, os.WriteFile(draft, []byte("pending"), 0600))
			heads := func() string {
				t.Helper()
				out, err := s.Git.Run(ctx, "for-each-ref", "refs/heads/")
				require.NoError(t, err)
				return out
			}
			before := heads()
			err := s.Engine.RestoreSnapshot(ctx, id)
			if op == "unrelated" {
				require.NoError(t, err)
				require.NotEqual(t, before, heads())
			} else {
				require.Equal(t, before, heads())
				require.ErrorContains(t, err, "another worktree")
			}
			data, err := os.ReadFile(draft)
			require.NoError(t, err)
			require.Equal(t, "pending", string(data))
			if op == "bisect" {
				peer("bisect", "reset")
			} else {
				peer("rebase", "--abort")
			}
		})
	}
}
