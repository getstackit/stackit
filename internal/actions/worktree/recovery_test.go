package worktree_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// Panic bypasses the actions' normal error rollback. Every subsequent
// operation starts with a new engine, reading only durable Git state.
type crashEngine struct {
	engine.Engine
	at string
}

func (e crashEngine) stop(point string, err error) error {
	if point == e.at && err == nil {
		panic(point)
	}
	return err
}

func (e crashEngine) ReparentBranch(ctx context.Context, b, parent engine.Branch) error {
	return e.stop("parent", e.Engine.ReparentBranch(ctx, b, parent))
}

func (e crashEngine) AddWorktree(ctx context.Context, p engine.WorktreePath, branch string, mode git.WorktreeDetachMode) error {
	return e.stop("checkout", e.Engine.AddWorktree(ctx, p, branch, mode))
}

func (e crashEngine) RemoveWorktree(ctx context.Context, p engine.WorktreePath) error {
	return e.stop("remove", e.Engine.RemoveWorktree(ctx, p))
}

func (e crashEngine) PrepareWorktreeAnchorDeletion(ctx context.Context, name string) (*engine.WorktreeAnchorDeletion, error) {
	deletion, err := e.Engine.PrepareWorktreeAnchorDeletion(ctx, name)
	if err != nil {
		return nil, err
	}
	deleteAnchor := deletion.Delete
	deletion.Delete = func(ctx context.Context) error { return e.stop("delete", deleteAnchor(ctx)) }
	return deletion, nil
}

func (e crashEngine) PrepareParentUpdatesAfterRemovals(ctx context.Context, moves []engine.BranchParentUpdate, removed []string) (engine.PreparedParentUpdates, error) {
	apply, err := e.Engine.PrepareParentUpdatesAfterRemovals(ctx, moves, removed)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error { return e.stop("unparent", apply(ctx)) }, nil
}

func TestWorktreeCrash(t *testing.T) {
	t.Parallel()
	for _, point := range []string{"parent", "checkout", "remove", "unparent", "delete"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
			s.CreateBranch("feature").Commit("saved").TrackBranch("feature", "main").Checkout("main")
			tip, err := s.Scene.Repo.GetRevision("feature")
			require.NoError(t, err)
			fresh := func() worktree.Deps {
				t.Helper()
				d := depsFor(s)
				eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: d.RepoRoot, Trunk: "main", Git: git.NewRunnerWithPath(d.RepoRoot, nil)})
				require.NoError(t, err)
				d.Engine = eng
				return d
			}
			a := worktree.AttachOptions{Branch: "feature", Name: "worker"}
			d := worktree.DetachOptions{Selector: "worker"}
			broken := fresh()
			broken.Engine = crashEngine{Engine: broken.Engine, at: point}
			if point == "parent" || point == "checkout" {
				require.PanicsWithValue(t, point, func() { _, _ = worktree.AttachAction(ctx, broken, a) })
				var draft string
				if point == "checkout" {
					paths, err := fresh().Engine.ListWorktrees(ctx)
					require.NoError(t, err)
					holder := paths.PathForBranch("feature")
					require.NotEmpty(t, holder)
					draft = filepath.Join(holder.String(), "draft")
					require.NoError(t, os.WriteFile(draft, []byte("new edit"), 0600))
					_, err = worktree.AttachAction(ctx, fresh(), worktree.AttachOptions{Branch: "feature", Name: "elsewhere"})
					require.ErrorContains(t, err, "existing checkout")
				}
				attached, err := worktree.AttachAction(ctx, fresh(), a)
				require.NoError(t, err)
				require.DirExists(t, attached.Path.String())
				if draft != "" {
					data, err := os.ReadFile(draft)
					require.NoError(t, err)
					require.Equal(t, "new edit", string(data))
					require.NoError(t, os.Remove(draft))
				}
			} else {
				_, err := worktree.AttachAction(ctx, fresh(), a)
				require.NoError(t, err)
				broken = fresh()
				broken.Engine = crashEngine{Engine: broken.Engine, at: point}
				require.PanicsWithValue(t, point, func() { _ = worktree.DetachAction(ctx, broken, d) })
			}
			if point != "delete" {
				require.NoError(t, worktree.DetachAction(ctx, fresh(), d))
			}
			for i := range 2 {
				result, err := worktree.RepairAction(ctx, fresh(), worktree.RepairOptions{})
				require.NoError(t, err)
				if i > 0 {
					require.Empty(t, result.Repaired)
				}
				restarted := fresh().Engine
				owners, err := restarted.ListManagedWorktrees(ctx)
				require.NoError(t, err)
				require.Empty(t, owners)
				require.Equal(t, "main", restarted.GetBranch("feature").ParentOrTrunk())
				after, err := s.Scene.Repo.GetRevision("feature")
				require.NoError(t, err)
				require.Equal(t, tip, after)
			}
		})
	}
}

func TestResumeAttachRequiresPopulatedCheckout(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"no-checkout", "missing-file"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
			base := t.TempDir()
			s.RunGit("config", config.KeyWorktreeBasePath, base)
			s.CreateBranch("feature")
			const tracked = "tracked.txt"
			require.NoError(t, os.WriteFile(filepath.Join(s.Scene.Dir, tracked), []byte("committed\n"), 0o600))
			s.RunGit("add", tracked).RunGit("commit", "-m", "save tracked file")
			s.Rebuild().TrackBranch("feature", "main").Checkout("main")
			tip, err := s.Scene.Repo.GetRevision("feature")
			require.NoError(t, err)
			fresh := func() worktree.Deps {
				t.Helper()
				d := depsFor(s)
				eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: d.RepoRoot, Trunk: "main", Git: git.NewRunnerWithPath(d.RepoRoot, nil)})
				require.NoError(t, err)
				d.Engine = eng
				return d
			}
			opts := worktree.AttachOptions{Branch: "feature", Name: "worker"}
			broken := fresh()
			broken.Engine = crashEngine{Engine: broken.Engine, at: "parent"}
			require.PanicsWithValue(t, "parent", func() { _, _ = worktree.AttachAction(ctx, broken, opts) })
			path := filepath.Join(base, opts.Name)
			file := filepath.Join(path, tracked)
			if mode == "no-checkout" {
				s.RunGit("worktree", "add", "--no-checkout", path, "feature")
			} else {
				s.RunGit("worktree", "add", path, "feature")
				require.NoError(t, os.Remove(file))
			}
			require.NoFileExists(t, file)
			draft := filepath.Join(path, "draft.txt")
			require.NoError(t, os.WriteFile(draft, []byte("keep this\n"), 0o600))
			wt := git.NewRunnerWithPath(path, nil)
			before, err := wt.Run(ctx, "status", "--porcelain")
			require.NoError(t, err)
			require.Contains(t, before, tracked)

			_, err = worktree.AttachAction(ctx, fresh(), opts)
			require.ErrorContains(t, err, "checkout has missing or changed tracked files")
			require.ErrorContains(t, err, path)
			require.NoFileExists(t, file)
			after, err := wt.Run(ctx, "status", "--porcelain")
			require.NoError(t, err)
			require.Equal(t, before, after)
			owners, err := fresh().Engine.ListManagedWorktrees(ctx)
			require.NoError(t, err)
			require.Empty(t, owners)

			_, err = wt.Run(ctx, "restore", "--source=HEAD", "--staged", "--worktree", "--", ".")
			require.NoError(t, err)
			attached, err := worktree.AttachAction(ctx, fresh(), opts)
			require.NoError(t, err)
			require.Equal(t, path, attached.Path.String())
			populated, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, "committed\n", string(populated))
			saved, err := os.ReadFile(draft)
			require.NoError(t, err)
			require.Equal(t, "keep this\n", string(saved))
			afterTip, err := s.Scene.Repo.GetRevision("feature")
			require.NoError(t, err)
			require.Equal(t, tip, afterTip)
		})
	}
}
