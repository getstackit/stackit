package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getstackit/stackit/internal/cli/common"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/sync"
	"github.com/getstackit/stackit/internal/actions/undo"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

const prStateMerged = git.PRStateMerged

func TestSync(t *testing.T) {
	t.Parallel()
	t.Run("local parent is authoritative over GitHub PR base", func(t *testing.T) {
		t.Parallel()
		sh := scenario.NewRemoteScenario(t)

		// 1. Create a diamond-like structure:
		// main -> feature-a -> feature-b
		sh.CreateBranch("feature-a").
			CommitChange("file-a", "content-a").
			TrackBranch("feature-a", "main")

		sh.CreateBranch("feature-b").
			CommitChange("file-b", "content-b").
			TrackBranch("feature-b", "feature-a")

		eng := sh.Engine
		mainBranchName := eng.Trunk().Name()

		// Verify initial parent of feature-b is feature-a
		branchB := eng.GetBranch("feature-b")
		require.Equal(t, "feature-a", branchB.Parent().Name())

		// 2. Simulate GitHub PR metadata for feature-b pointing to main instead of feature-a
		// This simulates someone manually changing the PR base on GitHub
		t.Log("Simulating changed PR base on GitHub...")
		meta, err := sh.Metadata.ReadMetadata(t.Context(), "feature-b").One()
		require.NoError(t, err)

		prInfo := meta.GetPrInfo()
		if prInfo == nil {
			prInfo = &git.PrInfoPersistence{}
		}
		newBase := mainBranchName
		prInfo.Base = &newBase
		meta = meta.WithPrInfo(prInfo)

		err = sh.Metadata.WriteMetadata(t.Context(), "feature-b", meta)
		require.NoError(t, err)

		// 3. Run sync
		// Local parent is authoritative - GitHub PR base does NOT override local parent
		err = sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, nil)
		require.NoError(t, err)

		// 4. Verify local parent of feature-b is STILL feature-a (not changed to match GitHub)
		// Local metadata is authoritative; if a GitHub client were available,
		// sync would push the local parent to GitHub (not pull from GitHub)
		branchBAfter := eng.GetBranch("feature-b")
		require.Equal(t, "feature-a", branchBAfter.Parent().Name(), "Local parent should remain authoritative and not be changed by GitHub PR base")
	})

	t.Run("handles consolidation and deletion of merged branches", func(t *testing.T) {
		t.Parallel()
		sh := scenario.NewRemoteScenario(t)

		// 1. Create a chain of branches: main -> branch-a -> branch-b -> branch-c
		branchNames := []string{"branch-a", "branch-b", "branch-c"}
		currentParent := "main"
		for _, name := range branchNames {
			sh.CreateBranch(name).
				CommitChange(name+"-file", "content").
				TrackBranch(name, currentParent)
			currentParent = name
		}

		eng := sh.Engine
		mainBranchName := eng.Trunk().Name()

		// Batch read metadata for all individual branches at once
		metas, readErrs := sh.Metadata.ReadMetadata(t.Context(), branchNames...).Split()
		for branch, readErr := range readErrs {
			require.NoError(t, readErr, "failed to read metadata for %s", branch)
		}

		// Mark individual branches as merged
		for i, branch := range branchNames {
			meta := metas[branch]
			if meta == nil {
				meta = git.NewMeta()
			}
			prInfo := meta.GetPrInfo()
			if prInfo == nil {
				prInfo = &git.PrInfoPersistence{}
			}
			prNum := git.PRNumber(i + 1)
			state := prStateMerged
			base := mainBranchName
			prInfo.Number = &prNum
			prInfo.State = &state
			prInfo.Base = &base
			meta = meta.WithPrInfo(prInfo)
			err := sh.Metadata.WriteMetadata(t.Context(), branch, meta)
			require.NoError(t, err)
		}

		// 2. Create a "merge" branch representing a Squash & Merge of the whole stack
		// This branch will have the same content as branch-c but only one commit.
		mergeBranch := "merged-feature"
		sh.Checkout("main").
			CreateBranch(mergeBranch).
			CommitChange("merge-file", "merged content")

		// Mark merge branch as merged
		meta, err := sh.Metadata.ReadMetadata(t.Context(), mergeBranch).One()
		require.NoError(t, err)
		prNum := git.PRNumber(100)
		state := git.PRStateMerged
		base := mainBranchName
		meta = meta.WithPrInfo(&git.PrInfoPersistence{
			Number: &prNum,
			State:  &state,
			Base:   &base,
		})
		err = sh.Metadata.WriteMetadata(t.Context(), mergeBranch, meta)
		require.NoError(t, err)

		// 3. Run sync (which should call clean_branches)
		err = sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, nil)
		require.NoError(t, err)

		// 4. Verify all merged branches are deleted
		allLocalBranches, _ := sh.Scene.Repo.LocalBranches()
		for _, name := range branchNames {
			require.NotContains(t, allLocalBranches, name, "Merged branch %s should have been deleted", name)
		}
		require.NotContains(t, allLocalBranches, mergeBranch, "Merged merge branch should have been deleted")
	})

	t.Run("handles diamond dependency during sync", func(t *testing.T) {
		t.Parallel()
		sh := scenario.NewRemoteScenario(t)

		// Create: main -> a -> b
		//                \-> c
		sh.CreateBranch("a").CommitChange("a", "a").TrackBranch("a", "main")
		sh.CreateBranch("b").CommitChange("b", "b").TrackBranch("b", "a")
		sh.Checkout("main")
		sh.CreateBranch("c").CommitChange("c", "c").TrackBranch("c", "a")

		// Update GitHub info: 'a' is merged, 'b' is open pointing to 'main', 'c' is open pointing to 'a'
		eng := sh.Engine
		mainBranchName := eng.Trunk().Name()

		// a: MERGED into main
		metaA, _ := sh.Metadata.ReadMetadata(t.Context(), "a").One()
		prNumA := git.PRNumber(1)
		stateA := prStateMerged
		baseA := mainBranchName
		metaA = metaA.WithPrInfo(&git.PrInfoPersistence{
			Number: &prNumA,
			State:  &stateA,
			Base:   &baseA,
		})
		_ = sh.Metadata.WriteMetadata(t.Context(), "a", metaA)

		// b: OPEN pointing to main
		metaB, _ := sh.Metadata.ReadMetadata(t.Context(), "b").One()
		prNumB := git.PRNumber(2)
		stateB := git.PRStateOpen
		baseB := mainBranchName
		metaB = metaB.WithPrInfo(&git.PrInfoPersistence{
			Number: &prNumB,
			State:  &stateB,
			Base:   &baseB,
		})
		_ = sh.Metadata.WriteMetadata(t.Context(), "b", metaB)

		// 1. Run sync
		err := sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, nil)
		require.NoError(t, err)

		// 2. Verify 'a' is deleted
		allLocalBranches, _ := sh.Scene.Repo.LocalBranches()
		require.NotContains(t, allLocalBranches, "a")

		// 3. Verify 'b' is reparented to 'main' (because GitHub says so)
		require.Equal(t, "main", eng.GetBranch("b").Parent().Name())

		// 4. Verify 'c' is reparented to 'main' (because 'a' was deleted)
		require.Equal(t, "main", eng.GetBranch("c").Parent().Name())
	})
}

func TestSyncDraftPRs(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)

	// Create branch-a on main
	sh.CreateBranch("branch-a").
		CommitChange("file-a", "content-a").
		TrackBranch("branch-a", "main")

	eng := sh.Engine
	mainBranchName := eng.Trunk().Name()

	// 1. Simulate GitHub PR metadata for branch-a being a DRAFT
	t.Log("Simulating DRAFT PR on GitHub...")
	meta, err := sh.Metadata.ReadMetadata(t.Context(), "branch-a").One()
	require.NoError(t, err)

	prNum := git.PRNumber(1)
	state := git.PRStateOpen
	base := mainBranchName
	isDraft := true
	meta = meta.WithPrInfo(&git.PrInfoPersistence{
		Number:  &prNum,
		State:   &state,
		Base:    &base,
		IsDraft: &isDraft,
	})

	err = sh.Metadata.WriteMetadata(t.Context(), "branch-a", meta)
	require.NoError(t, err)

	// 2. Verify it's a draft locally
	branch := eng.GetBranch("branch-a")
	prInfo, _ := branch.PrInfo()
	require.True(t, prInfo.IsDraft())

	// 3. Run sync
	err = sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, nil)
	require.NoError(t, err)

	// 4. Verify branch still exists (drafts shouldn't be deleted)
	allLocalBranches, _ := sh.Scene.Repo.LocalBranches()
	require.Contains(t, allLocalBranches, "branch-a")
}

func TestSyncCleanupDiamond(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)

	// Create: main -> a -> b
	//                \-> c
	sh.CreateBranch("a").CommitChange("a", "a").TrackBranch("a", "main")
	sh.CreateBranch("b").CommitChange("b", "b").TrackBranch("b", "a")
	sh.Checkout("a")
	sh.CreateBranch("c").CommitChange("c", "c").TrackBranch("c", "a")

	eng := sh.Engine
	mainBranchName := eng.Trunk().Name()

	// Mark 'a' as merged
	metaA, _ := sh.Metadata.ReadMetadata(t.Context(), "a").One()
	prNum := git.PRNumber(1)
	state := prStateMerged
	base := mainBranchName
	metaA = metaA.WithPrInfo(&git.PrInfoPersistence{
		Number: &prNum,
		State:  &state,
		Base:   &base,
	})
	_ = sh.Metadata.WriteMetadata(t.Context(), "a", metaA)

	// Mark 'b' as merged
	metaB, _ := sh.Metadata.ReadMetadata(t.Context(), "b").One()
	prNumB := git.PRNumber(2)
	stateB := git.PRStateMerged
	baseB := mainBranchName
	metaB = metaB.WithPrInfo(&git.PrInfoPersistence{
		Number: &prNumB,
		State:  &stateB,
		Base:   &baseB,
	})
	_ = sh.Metadata.WriteMetadata(t.Context(), "b", metaB)

	// Run sync
	err := sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, nil)
	require.NoError(t, err)

	// Verify 'a' and 'b' are deleted, but 'c' remains (not merged)
	allLocalBranches, _ := sh.Scene.Repo.LocalBranches()
	require.NotContains(t, allLocalBranches, "a")
	require.NotContains(t, allLocalBranches, "b")
	require.Contains(t, allLocalBranches, "c")

	// Verify 'c' is reparented to 'main'
	require.Equal(t, "main", eng.GetBranch("c").Parent().Name())
}

func TestSyncSquashMergedRootPreservesChildCommitBoundaries(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)

	// Create stack: main -> A(2 commits) -> B -> C
	sh.CreateBranch("branch-a").
		CommitChange("shared.txt", "a-v1").
		CommitChange("shared.txt", "a-v2").
		TrackBranch("branch-a", "main")

	sh.CreateBranch("branch-b").
		CommitChange("child-b.txt", "b-change").
		TrackBranch("branch-b", "branch-a")

	sh.CreateBranch("branch-c").
		CommitChange("child-c.txt", "c-change").
		TrackBranch("branch-c", "branch-b")

	eng := sh.Engine
	mainBranchName := eng.Trunk().Name()

	// Simulate squash merge of branch-a: apply final A tree state on main as one commit.
	sh.Checkout("main")
	sh.CommitChange("shared.txt", "a-v2")

	// Mark branch-a PR as merged so sync cleanup deletes it.
	metaA, err := sh.Metadata.ReadMetadata(t.Context(), "branch-a").One()
	require.NoError(t, err)
	prNum := git.PRNumber(1)
	state := prStateMerged
	base := mainBranchName
	metaA = metaA.WithPrInfo(&git.PrInfoPersistence{
		Number: &prNum,
		State:  &state,
		Base:   &base,
	})
	err = sh.Metadata.WriteMetadata(t.Context(), "branch-a", metaA)
	require.NoError(t, err)

	// Run sync+restack from main.
	sh.Checkout("main")
	err = sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil)
	require.NoError(t, err)

	allLocalBranches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, allLocalBranches, "branch-a")

	require.Equal(t, "main", eng.GetBranch("branch-b").Parent().Name())
	require.Equal(t, "branch-b", eng.GetBranch("branch-c").Parent().Name())

	// Core regression assertions: B and C keep their own commit boundaries.
	// If A commits were replayed into B/C, these counts would be inflated.
	require.Equal(t, 1, sh.BranchCommitCount("branch-b"))
	require.Equal(t, 1, sh.BranchCommitCount("branch-c"))

	sh.ExpectBranchFixed("branch-b").
		ExpectBranchFixed("branch-c")
}

// TestSyncDoesNotLeaveIndexState verifies that after sync cleans up merged branches
// and restacks remaining branches, the working directory is left in a clean state
// with no staged changes. This is a regression test for the bug where the Git index
// would retain stale state after multiple rebase operations during RestackBranches.
func TestSyncDoesNotLeaveIndexState(t *testing.T) {
	t.Parallel()
	t.Run("sync from detached HEAD does not leave staged changes", func(t *testing.T) {
		t.Parallel()
		sh := scenario.NewRemoteScenario(t)

		// Create a simple stack
		sh.CreateBranch("feature").
			CommitChange("feature.txt", "feature content").
			TrackBranch("feature", "main")

		eng := sh.Engine
		mainBranchName := eng.Trunk().Name()

		// Mark feature as merged
		meta, err := sh.Metadata.ReadMetadata(t.Context(), "feature").One()
		require.NoError(t, err)
		prNum := git.PRNumber(1)
		state := prStateMerged
		base := mainBranchName
		meta = meta.WithPrInfo(&git.PrInfoPersistence{
			Number: &prNum,
			State:  &state,
			Base:   &base,
		})
		err = sh.Metadata.WriteMetadata(t.Context(), "feature", meta)
		require.NoError(t, err)

		// Detach HEAD at main
		mainRev, err := sh.Scene.Repo.RunGitCommandAndGetOutput("rev-parse", "main")
		require.NoError(t, err)
		err = sh.Scene.Repo.RunGitCommand("checkout", "--detach", strings.TrimSpace(mainRev))
		require.NoError(t, err)

		// Run sync
		err = sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil)
		require.NoError(t, err)

		// Verify clean status
		requireCleanWorkingTree(t, sh)
	})

	t.Run("sync with rebase that moves commits does not leave staged changes", func(t *testing.T) {
		t.Parallel()
		// This test creates a scenario where the rebase actually moves commits,
		// which is more likely to trigger index state issues.
		sh := scenario.NewRemoteScenario(t)

		// 1. Create initial stack: main -> feature -> child
		sh.CreateBranch("feature").
			CommitChange("feature.txt", "feature v1").
			TrackBranch("feature", "main")

		sh.CreateBranch("child").
			CommitChange("child.txt", "child content").
			TrackBranch("child", "feature")

		eng := sh.Engine
		mainBranchName := eng.Trunk().Name()

		// 2. Go back to main and add a new commit (simulating trunk advancing)
		sh.Checkout("main").
			CommitChange("main-new.txt", "new content on main")

		// 3. Mark feature as merged (simulating squash-merge on GitHub)
		// Also simulate main having the feature's content
		sh.CommitChange("feature.txt", "feature v1")

		metaF, err := sh.Metadata.ReadMetadata(t.Context(), "feature").One()
		require.NoError(t, err)
		prNum := git.PRNumber(1)
		state := prStateMerged
		base := mainBranchName
		metaF = metaF.WithPrInfo(&git.PrInfoPersistence{
			Number: &prNum,
			State:  &state,
			Base:   &base,
		})
		err = sh.Metadata.WriteMetadata(t.Context(), "feature", metaF)
		require.NoError(t, err)

		// 4. Stay on main and run sync
		// This should:
		// - Delete feature (merged)
		// - Reparent child to main
		// - Restack child onto the new main (this requires actual commit movement)
		err = sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil)
		require.NoError(t, err)

		// 5. Verify main has clean status
		requireCleanWorkingTree(t, sh)

		// 6. Verify feature was deleted
		allLocalBranches, err := sh.Scene.Repo.LocalBranches()
		require.NoError(t, err)
		require.NotContains(t, allLocalBranches, "feature")

		// 7. Verify child was reparented to main
		childBranch := eng.GetBranch("child")
		require.NotNil(t, childBranch.Parent())
		require.Equal(t, mainBranchName, childBranch.Parent().Name())
	})

	t.Run("sync skips deletion of branch with unpushed commits", func(t *testing.T) {
		t.Parallel()
		sh := scenario.NewRemoteScenario(t)

		// Create a branch and track it
		sh.CreateBranch("feature").
			CommitChange("feature-file", "content").
			TrackBranch("feature", "main")

		eng := sh.Engine
		mainBranchName := eng.Trunk().Name()

		// Push the branch once so the extra commit below is detected as unpushed.
		sh.Checkout("feature")
		err := sh.Scene.Repo.PushBranch("origin", "feature")
		require.NoError(t, err)

		// Add an unpushed local commit
		sh.CommitChange("extra.txt", "unpushed work")

		// Mark feature as merged via PR metadata
		meta, err := sh.Metadata.ReadMetadata(t.Context(), "feature").One()
		require.NoError(t, err)
		prNum := git.PRNumber(1)
		state := prStateMerged
		base := mainBranchName
		meta = meta.WithPrInfo(&git.PrInfoPersistence{
			Number: &prNum,
			State:  &state,
			Base:   &base,
		})
		err = sh.Metadata.WriteMetadata(t.Context(), "feature", meta)
		require.NoError(t, err)

		// Go back to main for sync
		sh.Checkout("main")

		// Run sync (non-interactive - should skip unpushed branches)
		err = sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, nil)
		require.NoError(t, err)

		// Feature branch should NOT be deleted because it has unpushed commits
		allLocalBranches, err := sh.Scene.Repo.LocalBranches()
		require.NoError(t, err)
		require.Contains(t, allLocalBranches, "feature",
			"branch with unpushed changes should not be deleted during sync")

		// A warning should have been emitted (check output buffer)
		require.Contains(t, sh.Output.String(), "unpushed",
			"sync should warn about branches with unpushed changes")
	})
}

// disableCommitSigning stops the test repo from inheriting commit.gpgsign=true
// from a global config. The engine's restack invokes `git commit` without
// stripping global config, so any signing requirement from the host env
// breaks rebase. Local config wins over global, so this is safe in CI too.
func disableCommitSigning(t *testing.T, sh *scenario.Scenario) {
	t.Helper()
	require.NoError(t, sh.Scene.Repo.RunGitCommand("config", "commit.gpgsign", "false"))
	require.NoError(t, sh.Scene.Repo.RunGitCommand("config", "tag.gpgsign", "false"))
}

// setupTwoBranchSquashScenario creates main->branch-a->branch-b, simulates a squash-merge
// of branch-a onto main, and marks it MERGED. Returns the trunk name.
// Used by the 8 TestSquashMerge* and TestUserDeleted/Rebased tests.
func setupTwoBranchSquashScenario(t *testing.T, sh *scenario.Scenario) string {
	t.Helper()
	sh.CreateBranch("branch-a").
		CommitChange("file-a", "a").
		TrackBranch("branch-a", "main")
	sh.CreateBranch("branch-b").
		CommitChange("file-b", "b").
		TrackBranch("branch-b", "branch-a")
	mainName := sh.Engine.Trunk().Name()
	sh.Checkout("main")
	sh.CommitChange("file-a", "a")
	markPrMerged(t, sh, "branch-a", 1, mainName)
	return mainName
}

// requireCleanWorkingTree asserts that the git index and working tree are clean.
func requireCleanWorkingTree(t *testing.T, sh *scenario.Scenario) {
	t.Helper()
	out, err := sh.Scene.Repo.RunGitCommandAndGetOutput("status", "--porcelain")
	require.NoError(t, err)
	require.Empty(t, strings.TrimSpace(out), "expected clean working tree")
}

// markPrMerged sets the PR metadata for branch to MERGED with the given base.
// Mirrors the inline pattern used elsewhere in sync_test.go.
func markPrMerged(t *testing.T, sh *scenario.Scenario, branch string, prNumber git.PRNumber, base string) {
	t.Helper()
	meta, err := sh.Metadata.ReadMetadata(t.Context(), branch).One()
	require.NoError(t, err)
	num := prNumber
	state := prStateMerged
	b := base
	meta = meta.WithPrInfo(&git.PrInfoPersistence{
		Number: &num,
		State:  &state,
		Base:   &b,
	})
	require.NoError(t, sh.Metadata.WriteMetadata(t.Context(), branch, meta))
}

// TestSquashMergeMiddleOfStack covers the case where a middle PR (B) is
// squash-merged on GitHub while its parent (A) is still open. The squash
// commit lands on A (the PR base), not on trunk. C must reparent to A,
// not skip over to trunk.
func TestSquashMergeMiddleOfStack(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	// main -> A -> B -> C
	sh.CreateBranch("branch-a").
		CommitChange("file-a", "a").
		TrackBranch("branch-a", "main")
	sh.CreateBranch("branch-b").
		CommitChange("file-b", "b").
		TrackBranch("branch-b", "branch-a")
	sh.CreateBranch("branch-c").
		CommitChange("file-c", "c").
		TrackBranch("branch-c", "branch-b")

	// GitHub squash-merges B's PR (base=A). The squash commit lands on A.
	sh.Checkout("branch-a")
	sh.CommitChange("file-b", "b")
	markPrMerged(t, sh, "branch-b", 2, "branch-a")

	sh.Checkout("main")
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-b", "merged middle branch should be deleted")
	require.Contains(t, branches, "branch-a", "open parent should remain")
	require.Contains(t, branches, "branch-c", "open child should remain")

	// C must hop to A (B's parent), not skip to main.
	require.Equal(t, "branch-a", sh.Engine.GetBranch("branch-c").Parent().Name(),
		"C should reparent to A, not main")
	require.Equal(t, "main", sh.Engine.GetBranch("branch-a").Parent().Name())

	// C keeps its own commits — A's squash content shouldn't replay into C.
	require.Equal(t, 1, sh.BranchCommitCount("branch-c"))
}

func TestSyncLinearStackDeletesMergedMiddleBranch(t *testing.T) {
	t.Parallel()
	testSyncMergedMiddleBranch(t, "none", "squash")
}

func TestSyncLinearStackKeepsCheckedOutMiddleBranch(t *testing.T) {
	t.Parallel()
	for _, holder := range []string{"primary", "dirty linked"} {
		for _, method := range []string{"squash", "merge", "rebase"} {
			t.Run(holder+"/"+method, func(t *testing.T) {
				t.Parallel()
				testSyncMergedMiddleBranch(t, holder, method)
			})
		}
	}
}

func testSyncMergedMiddleBranch(t *testing.T, holder, method string) {
	t.Helper()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	// main -> a -> b -> c, with both commits of b landed on a.
	sh.CreateBranch("a").CommitChange("a.txt", "a").TrackBranch("a", "main")
	sh.CreateBranch("b").CommitChange("b.txt", "b").CommitChange("b2.txt", "b2").TrackBranch("b", "a")
	sh.CreateBranch("c").CommitChange("c.txt", "c").TrackBranch("c", "b")
	sh.Checkout("a")
	switch method {
	case "squash":
		sh.RunGit("merge", "--squash", "b").RunGit("commit", "-m", "squash b")
	case "merge":
		sh.RunGit("merge", "--no-ff", "-m", "merge b", "b")
	case "rebase":
		sh.RunGit("cherry-pick", "-x", "a..b")
	}
	markPrMerged(t, sh, "b", 2, "a")

	// Recreate the action context from stack.shape, as the CLI does.
	require.NoError(t, sh.Scene.Repo.RunGitCommand("config", "--local", "stackit.stack.shape", config.StackShapeLinear))
	cfg, err := config.LoadConfig(sh.Scene.Dir)
	require.NoError(t, err)
	if holder == "primary" {
		// Run sync from a linked checkout while the primary worktree holds b.
		sh.Checkout("b")
		linked := t.TempDir() + "/linked"
		require.NoError(t, sh.Scene.Repo.RunGitCommand("worktree", "add", linked, "main"))
		sh.Context.RepoRoot = linked
	} else {
		sh.Checkout("main")
		if holder == "dirty linked" {
			// A clean linked worktree can be removed during cleanup.
			path := filepath.Join(t.TempDir(), "linked")
			sh.RunGit("worktree", "add", path, "b")
			require.NoError(t, os.WriteFile(filepath.Join(path, "draft.txt"), []byte("draft"), 0o600))
		}
	}
	before := sh.Git.ReadRevisions(t.Context(), "b", "c").Values()
	linearEngine, err := engine.NewEngine(t.Context(), engine.Options{
		RepoRoot:     sh.Context.RepoRoot,
		Trunk:        cfg.Trunk(),
		LinearStacks: cfg.StackShape() == config.StackShapeLinear,
	})
	require.NoError(t, err)
	sh.Engine = linearEngine
	sh.Context.Engine = linearEngine

	require.Equal(t, "main", linearEngine.CurrentBranch(t.Context()).Name())
	handler := &reparentRecordingHandler{}
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, handler))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	if holder != "none" {
		require.Equal(t, before, sh.Git.ReadRevisions(t.Context(), "b", "c").Values())
		require.Contains(t, branches, "b")
		require.Equal(t, []string{"b"}, handler.summary.HeldBranches)
		require.Len(t, handler.summary.WorktreeHolds, 1)
		require.Contains(t, handler.summary.WorktreeHolds[0].Reason, "worktree")
		require.False(t, handler.summary.UpToDate)
		require.Zero(t, handler.summary.BranchesReparented)
		require.Equal(t, "a", sh.Engine.GetBranch("b").Parent().Name())
		require.Equal(t, "b", sh.Engine.GetBranch("c").Parent().Name())
		return
	}
	require.NotContains(t, branches, "b")
	require.Equal(t, "a", sh.Engine.GetBranch("c").Parent().Name())
	require.Equal(t, 1, sh.BranchCommitCount("c"))
}

// TestSquashMergeMultipleAdjacentMergedInOneSync covers when both A and B
// were squash-merged on GitHub between syncs. C must reparent across both
// deletions to main in a single pass.
func TestSquashMergeMultipleAdjacentMergedInOneSync(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	sh.CreateBranch("branch-a").
		CommitChange("file-a", "a").
		TrackBranch("branch-a", "main")
	sh.CreateBranch("branch-b").
		CommitChange("file-b", "b").
		TrackBranch("branch-b", "branch-a")
	sh.CreateBranch("branch-c").
		CommitChange("file-c", "c").
		TrackBranch("branch-c", "branch-b")

	// Squash A and then B onto trunk (sequential GitHub merges).
	mainName := sh.Engine.Trunk().Name()
	sh.Checkout("main")
	sh.CommitChange("file-a", "a")
	sh.CommitChange("file-b", "b")

	markPrMerged(t, sh, "branch-a", 1, mainName)
	markPrMerged(t, sh, "branch-b", 2, mainName)

	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a")
	require.NotContains(t, branches, "branch-b")
	require.Contains(t, branches, "branch-c")

	// findNonDeletingAncestor must walk past both deletions to main.
	require.Equal(t, mainName, sh.Engine.GetBranch("branch-c").Parent().Name())

	// C should not have inherited A's or B's commits during restack.
	require.Equal(t, 1, sh.BranchCommitCount("branch-c"))

	requireCleanWorkingTree(t, sh)
}

// TestSquashMergeDiamondAllChildrenMerged covers a diamond where A is open
// and both children (B and C) get squash-merged on GitHub. Both children
// should be cleaned up; A is unaffected.
func TestSquashMergeDiamondAllChildrenMerged(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	// main -> A -> {B, C}
	sh.CreateBranch("branch-a").
		CommitChange("file-a", "a").
		TrackBranch("branch-a", "main")
	sh.CreateBranch("branch-b").
		CommitChange("file-b", "b").
		TrackBranch("branch-b", "branch-a")
	sh.Checkout("branch-a")
	sh.CreateBranch("branch-c").
		CommitChange("file-c", "c").
		TrackBranch("branch-c", "branch-a")

	// Both B and C squash-merged into A.
	sh.Checkout("branch-a")
	sh.CommitChange("file-b", "b")
	sh.CommitChange("file-c", "c")
	markPrMerged(t, sh, "branch-b", 2, "branch-a")
	markPrMerged(t, sh, "branch-c", 3, "branch-a")

	sh.Checkout("main")
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-b")
	require.NotContains(t, branches, "branch-c")
	require.Contains(t, branches, "branch-a", "open parent should survive losing both children")

	require.Equal(t, "main", sh.Engine.GetBranch("branch-a").Parent().Name())
}

// TestSquashMergeSyncWhileOnMergedBranch is a safety-invariants test:
// when the user runs sync while checked out on the doomed branch, sync
// must move HEAD off the branch before deletion, not leave detached HEAD.
// Per .claude/rules/safety-invariants.md "No Detached HEAD State".
func TestSquashMergeSyncWhileOnMergedBranch(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	setupTwoBranchSquashScenario(t, sh)

	// User is sitting on the about-to-be-deleted branch when they sync.
	sh.Checkout("branch-a")
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a")
	require.Contains(t, branches, "branch-b")

	// HEAD must point at a branch — not detached.
	headRef, err := sh.Scene.Repo.RunGitCommandAndGetOutput("symbolic-ref", "--quiet", "HEAD")
	require.NoError(t, err, "HEAD must be a symbolic ref (not detached) after sync deletes the checked-out branch")
	require.NotEmpty(t, strings.TrimSpace(headRef))

	requireCleanWorkingTree(t, sh)
}

// TestSquashMergeSyncWhileOnChildOfMergedBranch verifies that when the
// current branch is reparented mid-sync, HEAD continues to track that
// branch (now at its restacked commit) — the user does not get yanked
// onto trunk.
func TestSquashMergeSyncWhileOnChildOfMergedBranch(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	mainName := setupTwoBranchSquashScenario(t, sh)

	// User is on the surviving child while syncing.
	sh.Checkout("branch-b")
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a")
	require.Contains(t, branches, "branch-b")

	require.Equal(t, mainName, sh.Engine.GetBranch("branch-b").Parent().Name())

	// User stays on branch-b even though its parent changed under it.
	headRef, err := sh.Scene.Repo.RunGitCommandAndGetOutput("symbolic-ref", "--short", "HEAD")
	require.NoError(t, err)
	require.Equal(t, "branch-b", strings.TrimSpace(headRef))

	require.Equal(t, 1, sh.BranchCommitCount("branch-b"), "B should keep its single commit after restack onto trunk")

	requireCleanWorkingTree(t, sh)
}

// TestSquashMergeNoRestackLeavesGitRefsUntouched verifies that
// `--no-restack` still cleans up merged branches and updates metadata
// parents, but does NOT advance the children's git refs. This documents
// the partial-state contract for users who pass --no-restack expecting
// only cleanup.
func TestSquashMergeNoRestackLeavesGitRefsUntouched(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	mainName := setupTwoBranchSquashScenario(t, sh)

	bSHAbeforeSync, err := sh.Scene.Repo.RunGitCommandAndGetOutput("rev-parse", "branch-b")
	require.NoError(t, err)

	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{NoRestack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a", "cleanup should still run with --no-restack")
	require.Contains(t, branches, "branch-b")

	// Metadata parent updated to main even though restack was skipped.
	require.Equal(t, mainName, sh.Engine.GetBranch("branch-b").Parent().Name())

	// Git ref untouched: branch-b still points at its original commit.
	bSHAafterSync, err := sh.Scene.Repo.RunGitCommandAndGetOutput("rev-parse", "branch-b")
	require.NoError(t, err)
	require.Equal(t, strings.TrimSpace(bSHAbeforeSync), strings.TrimSpace(bSHAafterSync),
		"--no-restack must not move branch-b's git ref")

	requireCleanWorkingTree(t, sh)
}

// TestSquashMergeChildBecomesEmpty covers the case where a squash merge
// subsumes the child's diff (e.g., the merger combined A and B into one
// squash commit on trunk). After cleanup + restack, B is empty against
// trunk but should not be auto-deleted because no PR is marked merged
// for B.
func TestSquashMergeChildBecomesEmpty(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	// A introduces shared=v1; B advances it to v2.
	sh.CreateBranch("branch-a").
		CommitChange("shared", "v1").
		TrackBranch("branch-a", "main")
	sh.CreateBranch("branch-b").
		CommitChange("shared", "v2").
		TrackBranch("branch-b", "branch-a")

	// Squash-merge of A includes B's content too: trunk jumps straight
	// to v2 in one commit. (The reviewer combined the two PRs.)
	mainName := sh.Engine.Trunk().Name()
	sh.Checkout("main")
	sh.CommitChange("shared", "v2")
	markPrMerged(t, sh, "branch-a", 1, mainName)

	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a")
	require.Contains(t, branches, "branch-b", "B has no PR; should survive even if empty")

	require.Equal(t, mainName, sh.Engine.GetBranch("branch-b").Parent().Name())

	empty, err := sh.Engine.IsBranchEmpty(sh.Context.Context, "branch-b")
	require.NoError(t, err)
	require.True(t, empty, "B should be empty relative to main after squash subsumed its diff")

	requireCleanWorkingTree(t, sh)
}

// User-induced inconsistency cases:
// the user did something locally that left stackit's view of the world
// out of sync with reality. Each test documents what sync actually does.

// TestUserDeletedMergedBranchBeforeSync: user runs `git branch -D` on the
// merged branch directly (forgetting to use stackit). The engine sees the
// branch is gone; the child's metadata still references it. Sync should
// recover gracefully and reparent the child rather than crash.
func TestUserDeletedMergedBranchBeforeSync(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	mainName := setupTwoBranchSquashScenario(t, sh)

	// User reaches for raw git instead of stackit.
	require.NoError(t, sh.Scene.Repo.RunGitCommand("branch", "-D", "branch-a"))

	// Refresh the engine so it sees that branch-a is gone — equivalent to a
	// fresh CLI invocation.
	require.NoError(t, sh.Engine.Rebuild(t.Context(), mainName))

	// Sync runs and shouldn't error.
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a")
	require.Contains(t, branches, "branch-b")

	// B must reparent to trunk now that A is gone, with A's stale metadata
	// cleaned up. The ghost-detection path in buildDeletionPlanAndReparent
	// synthesizes a deletion entry for A so the existing reparent + cleanup
	// machinery runs against it.
	bParent := sh.Engine.GetBranch("branch-b").Parent()
	require.NotNil(t, bParent, "B must have a parent entry after sync")
	require.Equal(t, mainName, bParent.Name(),
		"B should reparent to trunk now that A is gone")

	// Stale metadata for the ghost should be cleaned up too — otherwise
	// the next sync would re-detect it and churn pointlessly.
	meta, err := sh.Metadata.ReadMetadata(t.Context(), "branch-a").One()
	require.NoError(t, err)
	require.True(t, meta == nil || meta.GetParentBranchName() == nil,
		"A's stale metadata should be cleared after sync")

	requireCleanWorkingTree(t, sh)
}

// TestUserManuallyRebasedChildBeforeSync: between the GitHub squash-merge
// and `stackit sync`, the user did `git rebase main child` directly.
// This rewrites child's history so the divergence point captured in
// metadata (parent's pre-squash tip) is no longer an ancestor of child.
//
// This test pins down today's behavior so we notice if it changes —
// either to a clearer error message or to graceful auto-recovery.
func TestUserManuallyRebasedChildBeforeSync(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	mainName := setupTwoBranchSquashScenario(t, sh)

	// User reaches for `git rebase` directly, rewriting B's history.
	// B is now based on main's new tip — A's old tip is no longer in B's history.
	require.NoError(t, sh.Scene.Repo.RunGitCommand("rebase", mainName, "branch-b"))

	err := sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil)
	// Document current behavior: errors loudly, A is left in place.
	// If a future change makes sync recover gracefully, update both branches
	// of this assertion together.
	if err != nil {
		require.Contains(t, err.Error(), "divergence point",
			"if sync errors here, the message should still mention divergence point so users can diagnose")
		branches, lerr := sh.Scene.Repo.LocalBranches()
		require.NoError(t, lerr)
		require.Contains(t, branches, "branch-a",
			"sync aborted before deletion — A should still exist")
		require.Contains(t, branches, "branch-b")
		return
	}
	// Future-graceful path: if sync ever handles this without error,
	// it must still leave the world consistent.
	branches, lerr := sh.Scene.Repo.LocalBranches()
	require.NoError(t, lerr)
	require.NotContains(t, branches, "branch-a")
	require.Contains(t, branches, "branch-b")
	require.Equal(t, mainName, sh.Engine.GetBranch("branch-b").Parent().Name())
}

// TestMergeCommitNotSquash: GitHub merged the PR with the merge-commit
// strategy (not squash), so trunk has A's actual commits in its history.
// The MERGED metadata path AND the IsMerged git path both fire; verify
// cleanup runs cleanly.
func TestMergeCommitNotSquash(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	sh.CreateBranch("branch-a").
		CommitChange("file-a", "a").
		TrackBranch("branch-a", "main")
	sh.CreateBranch("branch-b").
		CommitChange("file-b", "b").
		TrackBranch("branch-b", "branch-a")

	mainName := sh.Engine.Trunk().Name()

	// Merge-commit strategy: trunk now contains A's real commits via a merge,
	// not a single squash. A's tip becomes an ancestor of trunk.
	sh.Checkout("main")
	require.NoError(t, sh.Scene.Repo.RunGitCommand("merge", "--no-ff", "branch-a", "-m", "Merge A"))
	markPrMerged(t, sh, "branch-a", 1, mainName)

	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a", "merge-committed branch should be cleaned up too")
	require.Contains(t, branches, "branch-b")

	require.Equal(t, mainName, sh.Engine.GetBranch("branch-b").Parent().Name())

	// B's commit boundary must be preserved — A's commits are already in trunk.
	require.Equal(t, 1, sh.BranchCommitCount("branch-b"), "B should have its own commit only, not a duplicate of A's")

	requireCleanWorkingTree(t, sh)
}

// TestUserLocallyAdvancedTrunkBeforeSync: user did `git pull` (or some
// equivalent) and trunk locally is already at the post-squash state when
// sync runs. The MERGED metadata + already-current trunk shouldn't cause
// double-application or restack churn on the surviving child.
//
// Running sync from main here is also the regression test for the bug where
// the Git index retained stale state (staged changes on main) after the
// multiple rebase operations of cleanup + RestackBranches.
func TestUserLocallyAdvancedTrunkBeforeSync(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	disableCommitSigning(t, sh)

	sh.CreateBranch("branch-a").
		CommitChange("file-a", "a").
		TrackBranch("branch-a", "main")
	sh.CreateBranch("branch-b").
		CommitChange("file-b", "b").
		TrackBranch("branch-b", "branch-a")

	mainName := sh.Engine.Trunk().Name()

	// Squash already on trunk locally before sync starts.
	sh.Checkout("main")
	sh.CommitChange("file-a", "a")
	mainSHABeforeSync, err := sh.Scene.Repo.RunGitCommandAndGetOutput("rev-parse", mainName)
	require.NoError(t, err)

	markPrMerged(t, sh, "branch-a", 1, mainName)
	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{Restack: true}, nil))

	// Trunk shouldn't have moved — sync had nothing to apply on top of it.
	mainSHAAfterSync, err := sh.Scene.Repo.RunGitCommandAndGetOutput("rev-parse", mainName)
	require.NoError(t, err)
	require.Equal(t, strings.TrimSpace(mainSHABeforeSync), strings.TrimSpace(mainSHAAfterSync),
		"trunk must not move during sync when it's already at the merged state")

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a")
	require.Contains(t, branches, "branch-b")

	require.Equal(t, mainName, sh.Engine.GetBranch("branch-b").Parent().Name())

	require.Equal(t, 1, sh.BranchCommitCount("branch-b"))

	requireCleanWorkingTree(t, sh)
}

// TestSyncSnapshotPrecedesBranchCleanup pins where sync takes its rollback
// point. Sync deletes merged branches and reparents their children long before
// it reaches the restack phase that can halt on a conflict, so a snapshot taken
// at the restack phase would let `abort` announce it had restored the state
// before sync while every one of those deletions survived. Undoing a sync has
// to bring the deleted branch back.
func TestSyncSnapshotPrecedesBranchCleanup(t *testing.T) {
	t.Parallel()
	sh := scenario.NewRemoteScenario(t)
	mainName := setupTwoBranchSquashScenario(t, sh)

	// Also covers the "stale draft" bug: an empty merged branch must be
	// cleaned up even when it is the ancestor of another branch.
	isEmpty, err := sh.Engine.IsBranchEmpty(sh.Context.Context, "branch-a")
	require.NoError(t, err)
	require.True(t, isEmpty, "branch-a should be empty relative to main after its squash landed")

	require.NoError(t, sync.Action(sh.Context.Context, common.SyncDeps(sh.Context), sync.Options{}, nil))

	branches, err := sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.NotContains(t, branches, "branch-a", "sync should have deleted the merged branch")
	require.Equal(t, mainName, sh.Engine.GetBranch("branch-b").Parent().Name(),
		"the merged branch's child should be reparented to main")

	require.NoError(t, undo.Action(t.Context(), undo.Deps{Engine: sh.Context.Engine, Out: sh.Context.Output, RepoRoot: sh.Context.RepoRoot}, undo.Options{Force: true}, nil))

	branches, err = sh.Scene.Repo.LocalBranches()
	require.NoError(t, err)
	require.Contains(t, branches, "branch-a",
		"sync's snapshot must predate the cleanup it performs, or abort/undo silently keeps the deletions")
}
