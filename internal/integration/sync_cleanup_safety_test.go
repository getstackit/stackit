package integration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/sync"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func mergedParentCheckout(t *testing.T) (*scenario.Scenario, string) {
	t.Helper()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)
	sh.CreateBranch("a").CommitChange("a.txt", "a").TrackBranch("a", "main")
	sh.CreateBranch("b").CommitChange("b.txt", "b").TrackBranch("b", "a")
	sh.CreateBranch("c").CommitChange("c.txt", "c").TrackBranch("c", "b")
	sh.Checkout("a").RunGit("merge", "--no-ff", "-m", "Merge b", "b")
	markPrMerged(t, sh, "b", 2, "a")
	sh.Checkout("main")
	path := filepath.Join(t.TempDir(), "linked")
	sh.RunGit("worktree", "add", path, "b")
	return sh, path
}

func writeIgnoredDraft(t *testing.T, sh *scenario.Scenario, path string) string {
	t.Helper()
	exclude := filepath.Join(sh.Scene.Dir, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(exclude, []byte(".env\n"), 0o600))
	draft := filepath.Join(path, ".env")
	require.NoError(t, os.WriteFile(draft, []byte("local draft"), 0o600))
	dirty, err := sh.Engine.WorktreeHasUncommittedChanges(t.Context(), engine.WorktreePath(path))
	require.NoError(t, err)
	require.False(t, dirty)
	return draft
}

func TestSyncCleansMovedLinkedCheckout(t *testing.T) {
	t.Parallel()
	sh, path := mergedParentCheckout(t)
	// Git still lists the original path after the parent directory moves.
	old := filepath.Dir(path)
	moved := filepath.Join(t.TempDir(), "moved")
	require.NoError(t, os.Rename(old, moved))
	if err := os.Symlink(moved, old); err != nil {
		t.Skipf("cannot create directory symlink: %v", err)
	}
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, &sync.NullHandler{}))
	require.NoDirExists(t, filepath.Join(moved, filepath.Base(path)))
	require.Equal(t, "a", sh.Engine.GetBranch("c").ParentOrTrunk())
}

func TestSyncProtectsIgnoredLinkedCheckout(t *testing.T) {
	t.Parallel()
	sh, path := mergedParentCheckout(t)
	draft := writeIgnoredDraft(t, sh, path)
	deps := common.SyncDeps(sh.Context)
	opts := sync.Options{Restack: true}
	before := sh.Git.ReadRevisions(t.Context(), "b", "c", git.MetadataRefName("c")).Values()
	preview, err := sync.PlanDryRun(sh.Context.Context, deps, opts)
	require.NoError(t, err)
	require.NotContains(t, preview.Result().WouldClean, "b")
	require.NotContains(t, preview.Result().WouldRestack, "c")
	handler := &reparentRecordingHandler{}
	require.NoError(t, sync.Action(sh.Context.Context, deps, opts, handler))
	data, err := os.ReadFile(draft)
	require.NoError(t, err)
	require.Equal(t, "local draft", string(data))
	require.Equal(t, before, sh.Git.ReadRevisions(t.Context(), "b", "c", git.MetadataRefName("c")).Values())
	require.Equal(t, "b", sh.Engine.GetBranch("c").ParentOrTrunk())
	require.Equal(t, []string{"b"}, handler.summary.HeldBranches)
	require.Len(t, handler.summary.WorktreeHolds, 1)
	hints := common.WorktreeHints(handler.summary.WorktreeHolds, "st sync", "  ")
	require.Contains(t, hints, ".env")
	require.Contains(t, hints, "Move ignored files")
	require.NotContains(t, hints, "detach")
	require.NoError(t, os.Remove(draft))
	require.NoError(t, sync.Action(sh.Context.Context, deps, opts, &sync.NullHandler{}))
	require.NoDirExists(t, path)
	require.Equal(t, "a", sh.Engine.GetBranch("c").ParentOrTrunk())
}

func TestSyncSuggestsDetachForIgnoredManagedCheckout(t *testing.T) {
	t.Parallel()
	sh, path := mergedParentCheckout(t)
	require.NoError(t, sh.Engine.SetBranchType(t.Context(), sh.Engine.GetBranch("a"), git.BranchTypeWorktreeAnchor))
	require.NoError(t, sh.Engine.RegisterWorktree(t.Context(), engine.WorktreeRegistration{AnchorBranch: "a", Name: "my-cart", Path: engine.WorktreePath(path)}))
	draft := writeIgnoredDraft(t, sh, path)
	handler := &reparentRecordingHandler{}
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, handler))
	require.FileExists(t, draft)
	hints := common.WorktreeHints(handler.summary.WorktreeHolds, "st sync", "  ")
	require.Contains(t, hints, "st worktree detach -- my-cart")
	require.Contains(t, hints, "delete the checkout and all ignored files")
	require.NotContains(t, hints, "Inspect the worktree")
}

func TestSyncProtectsIgnoredEmptyManagedCheckout(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)
	sh.CreateBranch("anchor").TrackBranch("anchor", "main").Checkout("main")
	require.NoError(t, sh.Engine.SetBranchType(t.Context(), sh.Engine.GetBranch("anchor"), git.BranchTypeWorktreeAnchor))
	path := filepath.Join(t.TempDir(), "managed")
	sh.RunGit("worktree", "add", path, "anchor")
	require.NoError(t, sh.Engine.RegisterWorktree(t.Context(), engine.WorktreeRegistration{AnchorBranch: "anchor", Name: "managed", Path: engine.WorktreePath(path)}))
	draft := writeIgnoredDraft(t, sh, path)
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, &sync.NullHandler{}))
	data, err := os.ReadFile(draft)
	require.NoError(t, err)
	require.Equal(t, "local draft", string(data))
	registration, err := sh.Engine.GetWorktreeForStack(t.Context(), "anchor")
	require.NoError(t, err)
	require.NotNil(t, registration)
}

type cleanupFailure struct {
	engine.Engine
	stage    string
	removals int
}

func (e *cleanupFailure) ListWorktrees(ctx context.Context) (git.WorktreeList, error) {
	if e.stage == "inspect" {
		return nil, errors.New("cannot inspect checkouts")
	}
	return e.Engine.ListWorktrees(ctx)
}

func (e *cleanupFailure) RemoveWorktree(ctx context.Context, path engine.WorktreePath) error {
	e.removals++
	return e.Engine.RemoveWorktree(ctx, path)
}

func (e *cleanupFailure) PrepareParentUpdatesAfterRemovals(ctx context.Context, updates []engine.BranchParentUpdate, removed []string) (engine.PreparedParentUpdates, error) {
	if e.stage == "prepare" {
		return nil, errors.New("cannot prepare updates")
	}
	if e.stage == "apply" {
		return func(context.Context) error { return errors.New("cannot apply updates") }, nil
	}
	return e.Engine.PrepareParentUpdatesAfterRemovals(ctx, updates, removed)
}

func TestSyncCleanupRetainsCheckoutOnFailure(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"inspect", "prepare", "apply"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			sh, path := mergedParentCheckout(t)
			deps := common.SyncDeps(sh.Context)
			failure := &cleanupFailure{Engine: sh.Engine, stage: stage}
			deps.Cleanup.Engine = failure
			opts := sync.Options{Restack: true}
			if stage == "inspect" {
				_, err := sync.PlanDryRun(sh.Context.Context, deps, opts)
				require.ErrorContains(t, err, "cannot inspect")
			}
			err := sync.Action(sh.Context.Context, deps, opts, &sync.NullHandler{})
			require.ErrorContains(t, err, "cannot "+stage)
			if stage == "apply" {
				require.Equal(t, 1, failure.removals)
			} else {
				require.Zero(t, failure.removals)
			}
			checkouts, err := sh.Engine.ListWorktrees(t.Context())
			require.NoError(t, err)
			resolved, err := filepath.EvalSymlinks(path)
			require.NoError(t, err)
			require.Equal(t, engine.WorktreePath(resolved), checkouts.PathForBranch("b"))
			dirty, err := sh.Engine.WorktreeHasUncommittedChanges(t.Context(), engine.WorktreePath(path))
			require.NoError(t, err)
			require.False(t, dirty)
			require.Equal(t, "b", sh.Engine.GetBranch("c").ParentOrTrunk())

			require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), opts, &sync.NullHandler{}))
			require.NoDirExists(t, path)
			require.False(t, sh.Engine.GetBranch("b").IsTracked())
			require.Equal(t, "a", sh.Engine.GetBranch("c").ParentOrTrunk())
		})
	}
}

func TestSyncHoldsLockedCheckout(t *testing.T) {
	t.Parallel()
	sh, path := mergedParentCheckout(t)
	sh.RunGit("worktree", "lock", "--reason", "offline", path)
	deps := common.SyncDeps(sh.Context)
	opts := sync.Options{Restack: true}
	preview, err := sync.PlanDryRun(sh.Context.Context, deps, opts)
	require.NoError(t, err)
	require.NotContains(t, preview.Result().WouldClean, "b")
	handler := &reparentRecordingHandler{}
	require.NoError(t, sync.Action(sh.Context.Context, deps, opts, handler))
	require.Equal(t, []string{"b"}, handler.summary.HeldBranches)
	require.Equal(t, "b", sh.Engine.GetBranch("c").ParentOrTrunk())
	require.DirExists(t, path)
}
