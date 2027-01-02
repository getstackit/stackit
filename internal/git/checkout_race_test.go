package git_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

type saveAfterMove struct {
	git.Runner
	save func()
}

func (r saveAfterMove) UpdateBranchRefCAS(ctx context.Context, move git.BranchRefUpdate) error {
	if err := r.Runner.UpdateBranchRefCAS(ctx, move); err != nil {
		return err
	}
	r.save()
	return nil
}

func TestCheckoutRace(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"commit", "tracked", "ignored", "unrelated", "clean"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			s := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
			r := git.NewRunnerWithPath(s.Dir, nil)
			ctx := t.Context()
			run := func(args ...string) string {
				t.Helper()
				out, err := r.Run(ctx, args...)
				require.NoError(t, err)
				return out
			}
			write := func(name, body string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(s.Dir, name), []byte(body), 0600))
			}
			write(".gitignore", "ignored\n")
			write("tracked", "base")
			run("add", ".")
			run("commit", "-m", "base")
			old := run("rev-parse", "HEAD")
			run("switch", "-c", "incoming")
			write("ignored", "incoming")
			write("tracked", "incoming")
			run("add", "-f", "ignored", "tracked")
			run("commit", "-m", "incoming")
			next := run("rev-parse", "HEAD")
			run("switch", "main")
			path := git.WorktreePath(s.Dir)
			require.Empty(t, r.WorktreeResetBlocker(ctx, path, next))
			if kind == "commit" {
				run("commit", "--allow-empty", "-m", "peer")
			}
			before := run("rev-parse", "HEAD")
			writer := saveAfterMove{r, func() {
				if kind != "clean" {
					write(kind, "saved by peer")
				}
			}}
			err := git.PublishBranchCheckout(ctx, writer, path, git.BranchRefUpdate{Branch: "main", ExpectedOld: old, NewRevision: next})
			if kind == "commit" {
				require.Error(t, err)
				require.Equal(t, before, run("rev-parse", "HEAD"))
				return
			}
			require.Equal(t, next, run("rev-parse", "HEAD"))
			if kind != "clean" {
				got, readErr := os.ReadFile(filepath.Join(s.Dir, kind))
				require.NoError(t, readErr)
				require.Equal(t, "saved by peer", string(got))
			}
			if kind == "ignored" || kind == "tracked" {
				require.ErrorContains(t, err, "inspect the index")
				require.Equal(t, run("rev-parse", old+"^{tree}"), run("write-tree"))
			} else {
				require.NoError(t, err)
				require.Equal(t, run("rev-parse", next+"^{tree}"), run("write-tree"))
			}
		})
	}
}
