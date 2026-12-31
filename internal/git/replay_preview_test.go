package git_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

func TestPreviewReplay(t *testing.T) {
	t.Parallel()
	s := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
	ctx := t.Context()
	r := git.NewRunnerWithPath(s.Dir, nil)
	run := func(args ...string) string {
		out, err := r.Run(ctx, args...)
		require.NoError(t, err)
		return out
	}
	base := run("rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(s.Dir, "file"), []byte("one"), 0600))
	run("add", "file")
	run("commit", "-m", "one")
	head := run("rev-parse", "HEAD")
	run("checkout", "-b", "target", base)
	require.NoError(t, os.WriteFile(filepath.Join(s.Dir, "file"), []byte("two"), 0600))
	c, err := git.NewWorktreeComparison(s.Dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, c.Close()) }()
	for _, all := range []bool{true, false} {
		mod, err := c.PreviewModification(ctx, base, all, false)
		require.NoError(t, err)
		res, err := c.Replay(ctx, base, head, mod.Tip)
		require.NoError(t, err)
		require.Equal(t, all, len(res.Conflicts) > 0)
	}
	require.Equal(t, base, run("rev-parse", "HEAD"))
	require.Empty(t, run("diff", "--cached", "--stat"))
}
