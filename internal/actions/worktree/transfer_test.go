package worktree_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type transferEngine struct {
	engine.Engine
	beforeRegister func(engine.WorktreeRegistration) error
	failRelease    bool
}

var errInterrupted = errors.New("interrupted transfer")

func (e transferEngine) RegisterWorktree(ctx context.Context, reg engine.WorktreeRegistration) error {
	if e.beforeRegister != nil {
		if err := e.beforeRegister(reg); err != nil {
			return err
		}
	}
	return e.Engine.RegisterWorktree(ctx, reg)
}

func (e transferEngine) UnregisterWorktree(ctx context.Context, root string) error {
	if e.failRelease {
		return errInterrupted
	}
	return e.Engine.UnregisterWorktree(ctx, root)
}

func TestWorktreeTransfer(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"attach", "repair", "detach"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
			s.WithInitialCommit()
			s.CreateBranch("feature").Commit("work")
			s.TrackBranch("feature", "main")
			s.CreateBranch("child").Commit("more work")
			s.TrackBranch("child", "feature")
			s.Checkout("main")
			deps := depsFor(s)
			child := s.Engine.GetBranch("child")
			guard := func(here actions.Here) error {
				return actions.EnsureCanModify(ctx, s.Engine, here, child)
			}
			var attempted engine.WorktreeRegistration
			deps.Engine = transferEngine{Engine: s.Engine, beforeRegister: func(reg engine.WorktreeRegistration) error {
				if reg.AnchorBranch == "feature" { // restoring the legacy registration
					return nil
				}
				attempted = reg
				require.Equal(t, reg.AnchorBranch, s.Engine.GetStackRootForBranch(child))
				require.ErrorContains(t, guard(actions.Here{}), "no registration")
				return errInterrupted
			}}
			attach := worktree.AttachOptions{Branch: "feature"}
			switch operation {
			case "repair":
				path := engine.WorktreePath(t.TempDir())
				require.NoError(t, s.Engine.RegisterWorktree(ctx, engine.WorktreeRegistration{AnchorBranch: "feature", Name: "legacy", Path: path}))
				opts := worktree.RepairOptions{Selector: "legacy"}
				result, err := worktree.RepairAction(ctx, deps, opts)
				require.NoError(t, err)
				require.Len(t, result.Skipped, 1)
				require.Contains(t, result.Skipped[0].Reason, errInterrupted.Error())
				require.NotEmpty(t, attempted.AnchorBranch)
				require.Equal(t, "feature", s.Engine.GetStackRootForBranch(child))
				old, err := s.Engine.GetWorktreeForStack(ctx, "feature")
				require.NoError(t, err)
				require.NotNil(t, old)
				require.Equal(t, path, old.Path)
				result, err = worktree.RepairAction(ctx, depsFor(s), opts)
				require.NoError(t, err)
				require.Len(t, result.Repaired, 1)
				old.AnchorBranch = result.Repaired[0].AnchorBranch
				require.NoError(t, guard(actions.Here{InManagedWorktree: true, Worktree: old}))
				old.Path = engine.WorktreePath(t.TempDir())
				require.ErrorContains(t, guard(actions.Here{InManagedWorktree: true, Worktree: old}), "belongs to worktree")
				require.ErrorContains(t, guard(actions.Here{}), "belongs to worktree")
				return
			case "attach":
				_, err := worktree.AttachAction(ctx, deps, attach)
				require.ErrorIs(t, err, errInterrupted)
				require.NotEmpty(t, attempted.AnchorBranch)
				require.NoDirExists(t, attempted.Path.String())
				require.False(t, s.Engine.BranchNames().Contains(attempted.AnchorBranch))
				require.Equal(t, "feature", s.Engine.GetStackRootForBranch(child))
				require.NoError(t, guard(actions.Here{}))
			}

			created, err := worktree.AttachAction(ctx, depsFor(s), attach)
			require.NoError(t, err)
			detach := worktree.DetachOptions{Selector: "feature"}
			if operation == "detach" {
				deps.Engine = transferEngine{Engine: s.Engine, failRelease: true}
				require.ErrorIs(t, worktree.DetachAction(ctx, deps, detach), errInterrupted)
			}
			require.DirExists(t, created.Path.String())
			require.Equal(t, created.AnchorBranch, s.Engine.GetStackRootForBranch(child))
			owner, err := s.Engine.GetWorktreeForStack(ctx, created.AnchorBranch)
			require.NoError(t, err)
			require.NotNil(t, owner)
			require.Equal(t, created.Path, owner.Path)
			require.ErrorContains(t, guard(actions.Here{}), "belongs to worktree")
			require.NoError(t, guard(actions.Here{InManagedWorktree: true, Worktree: owner}))
			stale := *owner
			stale.Path = engine.WorktreePath(t.TempDir())
			require.ErrorContains(t, guard(actions.Here{InManagedWorktree: true, Worktree: &stale}), "belongs to worktree")
			require.NoError(t, worktree.DetachAction(ctx, depsFor(s), detach))
			require.NoDirExists(t, created.Path.String())
			require.Equal(t, "feature", s.Engine.GetStackRootForBranch(child))
			require.NoError(t, guard(actions.Here{}))
		})
	}
}

func TestDetachRestoresDependency(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
	s.CreateBranch("api").Commit("base").TrackBranch("api", "main")
	created, err := worktree.CreateAction(ctx, depsFor(s), worktree.CreateOptions{Name: "web", From: "api"})
	require.NoError(t, err)
	anchor := created.AnchorBranch
	s.RunGit("-C", created.Path.String(), "commit", "--allow-empty", "-m", "local anchor commit")
	local, err := s.Scene.Repo.GetRevision(anchor)
	require.NoError(t, err)
	s.Rebuild().CreateBranchFromQuiet("ui", anchor).TrackBranch("ui", anchor)
	s.Checkout("api").Commit("later")
	before, ok := s.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical).Branch(anchor)
	require.True(t, ok)
	require.Equal(t, "api", before.WorktreeBase)
	childMeta := git.MetadataRefName("ui")
	originalMetadata, err := s.Scene.Repo.GetRevision(childMeta)
	require.NoError(t, err)
	deps := depsFor(s)
	deps.Engine = transferEngine{Engine: s.Engine, failRelease: true}
	opts := worktree.DetachOptions{Selector: "web"}
	require.ErrorIs(t, worktree.DetachAction(ctx, deps, opts), errInterrupted)
	require.DirExists(t, created.Path.String())
	graph := s.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	after, ok := graph.Branch(anchor)
	require.True(t, ok)
	require.Equal(t, before.WorktreeBase, after.WorktreeBase)
	require.Equal(t, before.ParentBranchRevision, after.ParentBranchRevision)
	require.Equal(t, anchor, graph.StackRoot("ui"))
	ui, ok := graph.Branch("ui")
	require.True(t, ok)
	require.Equal(t, local, ui.ParentBranchRevision)
	restoredMetadata, err := s.Scene.Repo.GetRevision(childMeta)
	require.NoError(t, err)
	require.Equal(t, originalMetadata, restoredMetadata)
	require.NoError(t, worktree.DetachAction(ctx, depsFor(s), opts))
	require.Equal(t, "api", s.Engine.GetBranch("ui").ParentOrTrunk())
}
