package absorb

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// Simulate a process exit after the ref transaction, before deferred restoration.
type interruptedEngine struct{ engine.Engine }

func (interruptedEngine) RestoreAbsorb(context.Context, engine.AbsorbStash) error {
	return nil
}

func TestInterruptedAbsorb(t *testing.T) {
	t.Parallel()
	for _, point := range []string{"publish", "refresh", "index", "worktree", "partial", "complete", "edit", "collision"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a")
			s.Checkout("a")
			old := gitOutput(t, s, "rev-parse", "HEAD")
			stageFile(t, s, "a_test.txt", "accepted\n")
			stageFile(t, s, "empty", "")
			index := gitOutput(t, s, "write-tree")
			write := func(name, contents string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(s.Scene.Dir, name), []byte(contents), 0600))
			}
			write("a_test.txt", "unstaged\n")
			write("first", "one")
			write("second", "two")
			d := deps(s)
			d.Engine = interruptedEngine{s.Engine}
			require.NoError(t, Action(ctx, d, Options{Force: true}, nil))
			head := gitOutput(t, s, "rev-parse", "HEAD")
			require.NotEqual(t, old, head)
			require.Equal(t, "accepted", gitOutput(t, s, "show", "HEAD:a_test.txt"))

			// Recreate each checkout boundary of the interrupted restore.
			switch point {
			case "publish":
				s.RunGit("read-tree", "-u", "-m", head, old)
			case "refresh":
			case "index":
				stageFile(t, s, "empty", "")
			default:
				stageFile(t, s, "empty", "")
				write("a_test.txt", "unstaged\n")
			}
			switch point {
			case "partial", "complete":
				write("first", "one")
				if point == "complete" {
					write("second", "two")
				}
			case "edit", "collision":
				path, retry := "a_test.txt", "unstaged\n"
				if point == "collision" {
					path, retry = "first", "one"
				}
				write(path, "new work")
				require.Error(t, Abort(ctx, deps(s)))
				require.True(t, IsAbsorbInProgress(ctx, deps(s)))
				got, err := os.ReadFile(filepath.Join(s.Scene.Dir, path))
				require.NoError(t, err)
				require.Equal(t, "new work", string(got))
				write(path, retry)
			}
			require.NoError(t, Abort(ctx, deps(s)))
			require.False(t, IsAbsorbInProgress(ctx, deps(s)))
			require.NoError(t, Abort(ctx, deps(s)))
			require.Equal(t, head, gitOutput(t, s, "rev-parse", "HEAD"))
			require.Equal(t, index, gitOutput(t, s, "write-tree"))
			for path, want := range map[string]string{"a_test.txt": "unstaged\n", "first": "one", "second": "two", "empty": ""} {
				got, err := os.ReadFile(filepath.Join(s.Scene.Dir, path))
				require.NoError(t, err)
				require.Equal(t, want, string(got))
			}
		})
	}
}

// A published hunk may be absent from HEAD when restack was skipped.
// Reapplying the full stash here would silently stage the hunk again.
func TestInterruptedAbsorbOnAncestor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a", "b")
	s.Checkout("b")
	old := gitOutput(t, s, "rev-parse", "HEAD")
	stageFile(t, s, "a_test.txt", "accepted\n")
	stageFile(t, s, "empty", "")
	d := deps(s)
	d.Engine = interruptedEngine{s.Engine}
	require.NoError(t, Action(ctx, d, Options{Force: true, Restack: RestackNone}, nil))
	require.Equal(t, "accepted", gitOutput(t, s, "show", "a:a_test.txt"))
	require.NoError(t, Abort(ctx, deps(s)))
	require.Equal(t, old, gitOutput(t, s, "rev-parse", "HEAD"))
	require.Equal(t, "empty", gitOutput(t, s, "diff", "--cached", "--name-only"))
	require.Empty(t, gitOutput(t, s, "diff"))
}
