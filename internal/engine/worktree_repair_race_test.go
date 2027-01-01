package engine_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

type repairReader struct {
	git.Runner
	remaining int
	change    func()
}

func (r *repairReader) ListRefs(ctx context.Context, prefix string) (map[string]string, error) {
	result, err := r.Runner.ListRefs(ctx, prefix)
	if r.remaining > 0 && (prefix == git.WorktreePathRefPrefix || prefix == git.WorktreeRefPrefix) {
		r.remaining--
		if r.remaining == 0 {
			r.change()
		}
	}
	return result, err
}

func TestInterruptedPathRepair(t *testing.T) {
	t.Parallel()
	for _, point := range []string{"between", "replace", "restart"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
			r := git.NewRunnerWithPath(scene.Dir, nil)
			newEngine := func(runner git.Runner) engine.Engine {
				t.Helper()
				eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: scene.Dir, Trunk: "main", Git: runner})
				require.NoError(t, err)
				return eng
			}
			path := git.WorktreePath(t.TempDir())
			claim := func(name string) {
				t.Helper()
				require.NoError(t, r.WriteWorktreeMeta(ctx, name, &git.WorktreeMeta{AnchorBranch: name, Path: path}))
			}
			if point != "between" {
				// Interrupted legacy removal left only the reverse claim.
				claim("old")
				require.NoError(t, r.DeleteRefs(ctx, git.WorktreeRefName("old")))
			}
			reader := &repairReader{Runner: r}
			eng := newEngine(reader)
			reader.change = func() {
				if point == "replace" {
					n, err := newEngine(r).PruneOrphanedWorktreePathRefs(ctx)
					require.NoError(t, err)
					require.Equal(t, 1, n)
				}
				claim("new")
			}
			switch point {
			case "between":
				reader.remaining = 1
			case "replace":
				reader.remaining = 2
			}
			n, err := eng.PruneOrphanedWorktreePathRefs(ctx)
			require.Zero(t, reader.remaining)
			switch point {
			case "replace":
				require.Error(t, err)
				require.Zero(t, n)
			case "restart":
				require.NoError(t, err)
				require.Equal(t, 1, n)
				claim("new")
			default:
				require.NoError(t, err)
				require.Zero(t, n)
			}

			for range 2 {
				n, err = newEngine(r).PruneOrphanedWorktreePathRefs(ctx)
				require.NoError(t, err)
				require.Zero(t, n)
				refs, err := r.ListRefs(ctx, git.WorktreePathRefPrefix)
				require.NoError(t, err)
				require.Len(t, refs, 1)
				want, err := r.ReadRevisions(ctx, git.WorktreeRefName("new")).One()
				require.NoError(t, err)
				for _, value := range refs {
					require.Equal(t, want, value)
				}
			}
		})
	}
}
