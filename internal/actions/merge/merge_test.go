package merge_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/merge"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestAction(t *testing.T) {
	t.Parallel()
	t.Run("fails when not on a branch", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		// Detach HEAD
		s.RunGit("checkout", "HEAD~0").Rebuild()

		err := merge.Action(s.Context.Context, merge.DepsFrom(s.Context), merge.Options{
			DryRun:   false,
			Confirm:  false,
			Strategy: merge.StrategyBottomUp,
		})
		require.Error(t, err)
		// Either error is acceptable as it indicates merge is not allowed in detached state
		errorMessage := err.Error()
		require.True(t,
			errorMessage == "not on a branch" ||
				errorMessage == "cannot merge from trunk. You must be on a branch that has a PR",
			"unexpected error message: %s", errorMessage)
	})

	t.Run("fails when on trunk", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		// Make sure we're on main
		s.Checkout("main")

		// Verify we're on trunk
		require.True(t, s.Engine.CurrentBranch(t.Context()).IsTrunk())

		err := merge.Action(s.Context.Context, merge.DepsFrom(s.Context), merge.Options{
			DryRun:   false,
			Confirm:  false,
			Strategy: merge.StrategyBottomUp,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "cannot merge from trunk")
	})

	t.Run("fails when branch is not tracked", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			CreateBranch("untracked")

		// Verify branch is not tracked
		require.False(t, s.Engine.GetBranch("untracked").IsTracked())

		err := merge.Action(s.Context.Context, merge.DepsFrom(s.Context), merge.Options{
			DryRun:   false,
			Confirm:  false,
			Strategy: merge.StrategyBottomUp,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "not tracked")
	})

	t.Run("returns early when no PRs to merge", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
			})

		// Switch to branch1
		s.Checkout("branch1")

		// Verify branch is tracked
		require.True(t, s.Engine.GetBranch("branch1").IsTracked())

		err := merge.Action(s.Context.Context, merge.DepsFrom(s.Context), merge.Options{
			DryRun:   false,
			Confirm:  false,
			Strategy: merge.StrategyBottomUp,
		})
		// Should fail because no PRs found
		require.Error(t, err)
		require.Contains(t, err.Error(), "no open PRs found")
	})

	t.Run("dry run mode reports PRs without merging", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
			})

		// Add PR info
		prNumber := git.PRNumber(123)
		prInfo := &engine.PrInfo{Number: &prNumber, State: git.PRStateOpen, URL: "https://github.com/owner/repo/pull/123"}
		branch1 := s.Engine.GetBranch("branch1")
		err := s.Engine.UpsertPrInfo(t.Context(), branch1, prInfo)
		require.NoError(t, err)

		// Switch to branch1
		s.Checkout("branch1")

		// Verify branch is tracked and has PR info
		require.True(t, branch1.IsTracked())
		prInfo, err = branch1.PrInfo()
		require.NoError(t, err)
		require.NotNil(t, prInfo)

		err = merge.Action(s.Context.Context, merge.DepsFrom(s.Context), merge.Options{
			DryRun:   true,
			Confirm:  false,
			Strategy: merge.StrategyBottomUp,
		})
		require.NoError(t, err)
	})

	t.Run("preserves stack structure when merging bottom PR", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewRemoteScenario(t).
			WithStack(map[string]string{
				"branch-a": "main",
				"branch-b": "branch-a",
				"branch-c": "branch-b",
			})

		// Set up mock GitHub server with PRs
		mockConfig := testhelpers.NewMockGitHubServerConfig()
		mockConfig.PRs["branch-a"] = testhelpers.NewSamplePullRequest(testhelpers.SamplePRData{
			Number:  101,
			Title:   "Branch A",
			Head:    "branch-a",
			Base:    "main",
			State:   "open",
			HTMLURL: "https://github.com/owner/repo/pull/101",
		})
		mockConfig.PRs["branch-b"] = testhelpers.NewSamplePullRequest(testhelpers.SamplePRData{
			Number:  102,
			Title:   "Branch B",
			Head:    "branch-b",
			Base:    "branch-a",
			State:   "open",
			HTMLURL: "https://github.com/owner/repo/pull/102",
		})
		mockConfig.PRs["branch-c"] = testhelpers.NewSamplePullRequest(testhelpers.SamplePRData{
			Number:  103,
			Title:   "Branch C",
			Head:    "branch-c",
			Base:    "branch-b",
			State:   "open",
			HTMLURL: "https://github.com/owner/repo/pull/103",
		})

		rawClient, owner, repo := testhelpers.NewMockGitHubClient(t, mockConfig)
		githubClient := testhelpers.NewMockGitHubClientInterface(rawClient, owner, repo, mockConfig)

		// Add PR info to engine
		prA := git.PRNumber(101)
		branchA := s.Engine.GetBranch("branch-a")
		branchB := s.Engine.GetBranch("branch-b")
		branchC := s.Engine.GetBranch("branch-c")
		err := s.Engine.UpsertPrInfo(t.Context(), branchA, &engine.PrInfo{Number: &prA, State: git.PRStateOpen, Base: "main", URL: "https://github.com/owner/repo/pull/101"})
		require.NoError(t, err)

		prB := git.PRNumber(102)
		err = s.Engine.UpsertPrInfo(t.Context(), branchB, &engine.PrInfo{Number: &prB, State: git.PRStateOpen, Base: "branch-a", URL: "https://github.com/owner/repo/pull/102"})
		require.NoError(t, err)

		prC := git.PRNumber(103)
		err = s.Engine.UpsertPrInfo(t.Context(), branchC, &engine.PrInfo{Number: &prC, State: git.PRStateOpen, Base: "branch-b", URL: "https://github.com/owner/repo/pull/103"})
		require.NoError(t, err)

		// Switch to branch-a (the bottom PR we'll merge)
		s.Checkout("branch-a")

		// Create context with GitHub client
		s.Context.GitHubClient = githubClient

		// Execute merge plan (merge branch-a)
		plan, validation, err := merge.CreateMergePlan(s.Context.Context, s.Engine, s.Context.Output, s.Context.GitHubClient, merge.CreatePlanOptions{
			Strategy: merge.StrategyBottomUp,
			Force:    true,
		})
		require.NoError(t, err)
		require.NotNil(t, plan)
		require.True(t, validation.Valid)

		// Verify plan includes restacking upstack branches
		require.Contains(t, plan.UpstackBranches, "branch-b")
		require.Contains(t, plan.UpstackBranches, "branch-c")

		// Set up a remote so PullTrunk can work
		s.RunGit("push", "-u", "origin", "branch-a").
			RunGit("push", "-u", "origin", "branch-b").
			RunGit("push", "-u", "origin", "branch-c")

		// Now merge branch-a into main locally and push to simulate the PR merge
		s.CheckoutQuiet("main").
			RunGit("merge", "branch-a", "--no-ff", "-m", "Merge branch-a").
			RunGit("push", "origin", "main")

		// Switch back to branch-a for the merge execution
		s.Checkout("branch-a")

		// Execute the merge plan
		err = merge.Execute(s.Context.Context, merge.DepsFrom(s.Context), merge.ExecuteOptions{
			Plan:  plan,
			Force: true,
			// The mock reports a CI check; skip the real registration wait.
			CIRegistrationDelay: time.Millisecond,
		})
		require.NoError(t, err)

		// Verify PR base branches were updated correctly
		// branch-b should point to main (since branch-a was merged)
		updatedPRB, exists := mockConfig.UpdatedPRs[102]
		require.True(t, exists, "branch-b PR should have been updated")
		require.NotNil(t, updatedPRB.Base)
		require.NotNil(t, updatedPRB.Base.Ref)
		require.Equal(t, "main", *updatedPRB.Base.Ref, "branch-b PR base should be main after branch-a is merged")

		// branch-c should point to branch-b (not main - this is the bug fix!)
		updatedPRC, exists := mockConfig.UpdatedPRs[103]
		require.True(t, exists, "branch-c PR should have been updated")
		require.NotNil(t, updatedPRC.Base)
		require.NotNil(t, updatedPRC.Base.Ref)
		require.Equal(t, "branch-b", *updatedPRC.Base.Ref, "branch-c PR base should be branch-b (not main) to preserve stack structure")
	})
}

type mockHandler struct {
	merge.NullEventHandler
	completed bool
}

func (h *mockHandler) Complete(_ *merge.ConsolidationResult) {
	h.completed = true
}

func TestExecute_AlwaysCallsComplete(t *testing.T) {
	t.Parallel()

	t.Run("calls Complete on success", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
		handler := &mockHandler{}
		err := merge.Execute(s.Context.Context, merge.DepsFrom(s.Context), merge.ExecuteOptions{
			Plan:    &merge.Plan{Steps: []merge.PlanStep{}},
			Handler: handler,
		})
		require.NoError(t, err)
		require.True(t, handler.completed)
	})

	t.Run("calls Complete on failure", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
		handler := &mockHandler{}
		err := merge.Execute(s.Context.Context, merge.DepsFrom(s.Context), merge.ExecuteOptions{
			Plan: &merge.Plan{Steps: []merge.PlanStep{
				{StepType: merge.StepMergePR, BranchName: "non-existent", Description: "test failure"},
			}},
			Handler: handler,
		})
		require.Error(t, err)
		require.True(t, handler.completed)
	})
}
