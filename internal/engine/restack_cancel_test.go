package engine_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// Interrupt immediately after the real ref write, before the checkout reset.
type interruptRestackRunner struct {
	git.Runner
	cancel   context.CancelFunc
	resetErr error
}

func (g *interruptRestackRunner) UpdateRefs(ctx context.Context, updates []git.RefUpdate, message string) error {
	err := g.Runner.UpdateRefs(ctx, updates, message)
	if err == nil {
		g.cancel()
	}
	return err
}

func (g *interruptRestackRunner) Run(ctx context.Context, args ...string) (string, error) {
	if slices.Contains(args, "read-tree") && g.resetErr != nil {
		return "", g.resetErr
	}
	return g.Runner.Run(ctx, args...)
}

func TestRestackCancellationAfterRefMove(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"validated", "ordinary", "reset failure"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a", "b")
			s.Checkout("main").CommitChange("advance.txt", "advance main")
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			g := &interruptRestackRunner{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil), cancel: cancel}
			path := git.WorktreePath(filepath.Join(t.TempDir(), "sibling"))
			require.NoError(t, g.AddWorktree(ctx, path, "a", git.WorktreeAttached))
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: g})
			require.NoError(t, err)
			branches := engine.BranchesFromNames(eng, []string{"a", "b"})
			before := eng.BatchRevisions(ctx, branches)
			apply := func() (engine.RestackBatchResult, error) {
				return eng.RestackBranches(runCtx, branches, engine.RestackOpts{})
			}
			if mode != "ordinary" {
				plan, err := eng.PlanRestack(ctx, branches)
				require.NoError(t, err)
				prepared, report, err := eng.PrepareRestack(ctx, plan, engine.ValidateRebasesOpts{})
				require.NoError(t, err)
				require.True(t, report.Success)
				apply = func() (engine.RestackBatchResult, error) {
					return eng.ApplyRestack(runCtx, branches, prepared, engine.RestackOpts{})
				}
			}
			if mode == "reset failure" {
				g.resetErr = errors.New("index locked")
			}
			batch, err := apply()
			after := g.ReadRevisions(ctx, "a", "b").Values()
			require.NotEqual(t, before["a"], after["a"])
			require.Equal(t, before["b"], after["b"])
			if g.resetErr != nil {
				require.ErrorIs(t, err, g.resetErr)
				require.ErrorContains(t, err, path.String())
				return
			}
			dirty, statusErr := g.WorktreeHasTrackedChanges(ctx, path)
			require.NoError(t, statusErr)
			require.False(t, dirty, "the moved ref must match its index and files")
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, engine.RestackDone, batch.Results["a"].Result)
			require.Equal(t, []string{"b"}, batch.RemainingBranches)
			require.Empty(t, batch.ConflictBranch)
			current, err := g.GetCurrentBranch(ctx)
			require.NoError(t, err)
			require.Equal(t, "main", current)
		})
	}
}

// Reject a prepared update after replay. No checkout reset or branch ref
// write should be observable when preparation or the ref transaction fails.
type rejectRestackRunner struct {
	git.Runner
	blobErr error
	refErr  error
	resets  int
}

func (g *rejectRestackRunner) CreateBlobs(ctx context.Context, contents ...string) ([]string, error) {
	if g.blobErr != nil {
		return nil, g.blobErr
	}
	return g.Runner.CreateBlobs(ctx, contents...)
}

func (g *rejectRestackRunner) UpdateRefs(ctx context.Context, updates []git.RefUpdate, message string) error {
	if g.refErr != nil {
		return g.refErr
	}
	return g.Runner.UpdateRefs(ctx, updates, message)
}

func (g *rejectRestackRunner) Run(ctx context.Context, args ...string) (string, error) {
	if slices.Contains(args, "read-tree") {
		g.resets++
	}
	return g.Runner.Run(ctx, args...)
}

func TestRestackRejectsPartialPublication(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"metadata", "refs", "canceled"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a")
			s.Checkout("main").CommitChange("advance.txt", "advance main")
			g := &rejectRestackRunner{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil)}
			path := git.WorktreePath(filepath.Join(t.TempDir(), "sibling"))
			require.NoError(t, g.AddWorktree(ctx, path, "a", git.WorktreeAttached))
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: g})
			require.NoError(t, err)
			refs := []string{"a", git.MetadataRefName("a")}
			before := g.ReadRevisions(ctx, refs...).Values()
			require.Len(t, before, len(refs))
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			want := errors.New("injected failure")
			switch phase {
			case "metadata":
				g.blobErr = want
			case "refs":
				g.refErr = want
			case "canceled":
				cancel()
				want = context.Canceled
			}
			_, err = eng.RestackBranches(runCtx, engine.BranchesOf(eng.GetBranch("a")), engine.RestackOpts{})
			require.ErrorIs(t, err, want)
			require.Equal(t, before, g.ReadRevisions(ctx, refs...).Values())
			require.Zero(t, g.resets)
			current, err := g.GetCurrentBranch(ctx)
			require.NoError(t, err)
			require.Equal(t, "main", current)
		})
	}
}
