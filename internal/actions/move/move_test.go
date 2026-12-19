package move

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getstackit/stackit/internal/app/actiondeps"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// interactiveTestHandler simulates an interactive user for move tests. It
// records whether the prompt was issued and lets the test choose to proceed or
// cancel. It is *not* the production InteractiveMoveHandler — we want a
// minimal stub so action-layer tests do not depend on the cli package.
type interactiveTestHandler struct {
	NullHandler
	proceed bool
	prompts int
	preview Preview
}

func (h *interactiveTestHandler) IsInteractive() bool { return true }

func (h *interactiveTestHandler) PromptConfirmMove(p Preview) (bool, error) {
	h.prompts++
	h.preview = p
	return h.proceed, nil
}

func deps(s *scenario.Scenario) Deps {
	return Deps{Engine: s.Context.Engine, MutationDeps: actiondeps.Mutation(s.Context)}
}

// writeAndCommit writes content to a file at the repo root and commits it with
// the given message. Used to seed conflicting commits across branches.
func writeAndCommit(t *testing.T, s *scenario.Scenario, file, content, message string) {
	t.Helper()
	path := filepath.Join(s.Scene.Dir, file)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	s.RunGit("add", file).RunGit("commit", "-m", message).Rebuild()
}

func TestMoveAction(t *testing.T) {
	t.Parallel()
	t.Run("moves branch downstack and restacks descendants", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
				"branch2": "branch1",
				"branch3": "branch2",
			})

		// Verify initial state
		branchparent2Initial := s.Engine.GetBranch("branch2")
		parent2Initial := branchparent2Initial.Parent()
		require.NotNil(t, parent2Initial)
		require.Equal(t, "branch1", parent2Initial.Name())
		branchparent3Initial := s.Engine.GetBranch("branch3")
		parent3Initial := branchparent3Initial.Parent()
		require.NotNil(t, parent3Initial)
		require.Equal(t, "branch2", parent3Initial.Name())

		// Move branch2 from branch1 to main (downstack)
		err := Action(t.Context(), deps(s), Options{
			Source: "branch2",
			Onto:   "main",
		}, nil)
		require.NoError(t, err)

		// Verify new parent relationship
		branchparent2After := s.Engine.GetBranch("branch2")
		parent2After := branchparent2After.Parent()
		require.NotNil(t, parent2After)
		require.Equal(t, "main", parent2After.Name())
		graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)
		mainChildren := graph.Children(s.Engine.Trunk())
		require.Contains(t, mainChildren, "branch2")
		branch1Children := graph.Children(s.Engine.GetBranch("branch1"))
		require.NotContains(t, branch1Children, "branch2")

		// Verify branch3 still has branch2 as parent (descendant relationship preserved)
		branchparent3After := s.Engine.GetBranch("branch3")
		parent3After := branchparent3After.Parent()
		require.NotNil(t, parent3After)
		require.Equal(t, "branch2", parent3After.Name())
	})

	t.Run("moves branch upstack and restacks descendants", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branchA":  "main",
				"branchA2": "branchA",
				"branchB":  "main",
			})

		// Move branchA from main to branchB (upstack - moving to a sibling branch)
		err := Action(t.Context(), deps(s), Options{
			Source: "branchA",
			Onto:   "branchB",
		}, nil)
		require.NoError(t, err)

		// Verify new parent relationship
		branchparentA := s.Engine.GetBranch("branchA")
		parentA := branchparentA.Parent()
		require.NotNil(t, parentA)
		require.Equal(t, "branchB", parentA.Name())
		graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)
		branchBChildren := graph.Children(s.Engine.GetBranch("branchB"))
		require.Contains(t, branchBChildren, "branchA")
		mainChildren := graph.Children(s.Engine.Trunk())
		require.NotContains(t, mainChildren, "branchA")

		// Verify branchA2 still has branchA as parent (descendant relationship preserved)
		branchparentA2 := s.Engine.GetBranch("branchA2")
		parentA2 := branchparentA2.Parent()
		require.NotNil(t, parentA2)
		require.Equal(t, "branchA", parentA2.Name())
	})

	t.Run("moves branch across different stack trees", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branchA1": "main",
				"branchA2": "branchA1",
				"branchB1": "main",
				"branchB2": "branchB1",
			})

		// Move branchA2 from branchA1 to branchB1 (across stacks)
		err := Action(t.Context(), deps(s), Options{
			Source: "branchA2",
			Onto:   "branchB1",
		}, nil)
		require.NoError(t, err)

		// Verify new parent relationship
		branchparentA2 := s.Engine.GetBranch("branchA2")
		parentA2 := branchparentA2.Parent()
		require.NotNil(t, parentA2)
		require.Equal(t, "branchB1", parentA2.Name())
		graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)
		branchB1Children := graph.Children(s.Engine.GetBranch("branchB1"))
		require.Contains(t, branchB1Children, "branchA2")
		branchA1Children := graph.Children(s.Engine.GetBranch("branchA1"))
		require.NotContains(t, branchA1Children, "branchA2")
	})

	t.Run("defaults source to current branch", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
				"branch2": "branch1",
			})

		// Switch to branch2
		s.Checkout("branch2")

		// Move without specifying source (should use current branch)
		err := Action(t.Context(), deps(s), Options{
			Source: "", // Empty means use current branch
			Onto:   "main",
		}, nil)
		require.NoError(t, err)

		// Verify branch2 was moved
		branchparent2 := s.Engine.GetBranch("branch2")
		parent2 := branchparent2.Parent()
		require.NotNil(t, parent2)
		require.Equal(t, "main", parent2.Name())
	})

	t.Run("prevents moving trunk branch", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		err := Action(t.Context(), deps(s), Options{
			Source: "main",
			Onto:   "main", // Even if onto is same, should fail earlier
		}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "cannot move trunk branch")
	})

	t.Run("prevents moving onto itself", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
			})

		err := Action(t.Context(), deps(s), Options{
			Source: "branch1",
			Onto:   "branch1",
		}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "cannot move branch onto itself")
	})

	t.Run("prevents moving onto descendant (cycle detection)", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
				"branch2": "branch1",
				"branch3": "branch2",
			})

		// Try to move branch1 onto branch3 (which is a descendant of branch1)
		err := Action(t.Context(), deps(s), Options{
			Source: "branch1",
			Onto:   "branch3",
		}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "cannot move")
		require.Contains(t, err.Error(), "onto its own descendant")
	})

	t.Run("fails when source branch is not tracked", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			CreateBranch("untracked").
			Checkout("main")

		err := Action(t.Context(), deps(s), Options{
			Source: "untracked",
			Onto:   "main",
		}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "not tracked")
	})

	t.Run("fails when onto branch does not exist", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
			})

		err := Action(t.Context(), deps(s), Options{
			Source: "branch1",
			Onto:   "nonexistent",
		}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "does not exist")
	})

	t.Run("fails when not on branch and no source specified", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		// Detach HEAD
		s.RunGit("checkout", "HEAD~0").Rebuild()

		// Try to move without specifying source - should fail because we're in detached HEAD
		err := Action(t.Context(), deps(s), Options{
			Source: "",
			Onto:   "main",
		}, nil)
		require.Error(t, err)
		// The error should be either "not on a branch" or "cannot move trunk branch"
		errMsg := err.Error()
		require.True(t,
			strings.Contains(errMsg, "not on a branch") || strings.Contains(errMsg, "cannot move trunk branch"),
			"error should mention not on a branch or trunk: %s", errMsg)
	})

	t.Run("allows moving onto untracked branch", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
			}).
			CreateBranch("untracked").
			Checkout("main")

		// Move branch1 onto untracked branch (should work)
		err := Action(t.Context(), deps(s), Options{
			Source: "branch1",
			Onto:   "untracked",
		}, nil)
		require.NoError(t, err)

		// Verify new parent relationship
		branchparent1 := s.Engine.GetBranch("branch1")
		parent1 := branchparent1.Parent()
		require.NotNil(t, parent1)
		require.Equal(t, "untracked", parent1.Name())
	})

	t.Run("restacks all descendants after move", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
				"branch2": "branch1",
				"branch3": "branch2",
			})

		// Get initial revisions
		branch1RevBefore, _ := s.Scene.Repo.GetRevision("branch1")
		branch2RevBefore, _ := s.Scene.Repo.GetRevision("branch2")
		branch3RevBefore, _ := s.Scene.Repo.GetRevision("branch3")

		// Make a change to main to force restacking
		s.Checkout("main").
			Commit("new main change")

		// Move branch1 to main (which now has new commits)
		err := Action(t.Context(), deps(s), Options{
			Source: "branch1",
			Onto:   "main",
		}, nil)
		require.NoError(t, err)

		// Verify branches were restacked (revisions should have changed)
		branch1RevAfter, _ := s.Scene.Repo.GetRevision("branch1")
		branch2RevAfter, _ := s.Scene.Repo.GetRevision("branch2")
		branch3RevAfter, _ := s.Scene.Repo.GetRevision("branch3")

		// Revisions should be different (branches were rebased)
		require.NotEqual(t, branch1RevBefore, branch1RevAfter)
		require.NotEqual(t, branch2RevBefore, branch2RevAfter)
		require.NotEqual(t, branch3RevBefore, branch3RevAfter)

		// Verify all branches are still fixed (properly restacked)
		s.ExpectBranchFixed("branch1").
			ExpectBranchFixed("branch2").
			ExpectBranchFixed("branch3")
	})

	t.Run("fails when onto is not specified", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
			})

		err := Action(t.Context(), deps(s), Options{
			Source: "branch1",
			Onto:   "", // Empty onto
		}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "target branch must be specified")
	})

	t.Run("moves branch downstack without pulling along intermediate commits", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		// Create a clean stack: main -> branch1 -> branch2
		s.Checkout("main").CreateBranch("branch1").Commit("commit in branch1")
		branch1Commit, _ := s.Scene.Repo.GetRevision("HEAD")
		s.TrackBranch("branch1", "main")

		s.Checkout("branch1").CreateBranch("branch2").Commit("commit in branch2")
		s.TrackBranch("branch2", "branch1")

		// Move branch2 from branch1 to main
		err := Action(t.Context(), deps(s), Options{
			Source: "branch2",
			Onto:   "main",
		}, nil)
		require.NoError(t, err)

		// Verify branch2 only has its own commit relative to main
		// branch1's commit should NOT be in branch2's history anymore
		branch2Commits, err := s.Engine.GetCommitIDs(t.Context(), s.Engine.GetBranch("branch2"))
		require.NoError(t, err)

		// branch2 should only have 1 commit (the one we added to it)
		require.Len(t, branch2Commits, 1, "branch2 should only have 1 commit after move")
		require.NotEqual(t, branch1Commit, branch2Commits[0], "branch1's commit should not be in branch2")

		// Verify the commit message matches
		branch2MessagesData, err := s.Engine.GetAllCommits(t.Context(), s.Engine.GetBranch("branch2"))
		branch2Messages := branch2MessagesData.Subjects()
		require.NoError(t, err)
		require.Equal(t, "commit in branch2", branch2Messages[0])
	})

	t.Run("preserves PR information after move", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
				"branch2": "branch1",
			})

		// Add PR info to branch2
		branch2 := s.Engine.GetBranch("branch2")
		prNumber := git.PRNumber(123)
		prInfo := &engine.PrInfo{Number: &prNumber, Title: "Test PR", Body: "Test Body", State: "OPEN", Base: "branch1", URL: "https://github.com/owner/repo/pull/123"}
		err := s.Engine.UpsertPrInfo(t.Context(), branch2, prInfo)
		require.NoError(t, err)

		// Move branch2 to main
		err = Action(t.Context(), deps(s), Options{
			Source: "branch2",
			Onto:   "main",
		}, nil)
		require.NoError(t, err)

		// Verify PR info is preserved
		movedBranch2 := s.Engine.GetBranch("branch2")
		newPrInfo, err := movedBranch2.PrInfo()
		require.NoError(t, err)
		require.NotNil(t, newPrInfo)
		require.Equal(t, git.PRNumber(123), *newPrInfo.Number)
		require.Equal(t, "Test PR", newPrInfo.Title)
	})

	t.Run("moves branch after it has been amended", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
				"branch2": "branch1",
			})

		// Amend branch2
		s.Checkout("branch2").RunGit("commit", "--amend", "--no-edit", "-m", "amended commit")

		// Move branch2 to main
		err := Action(t.Context(), deps(s), Options{
			Source: "branch2",
			Onto:   "main",
		}, nil)
		require.NoError(t, err)

		// Verify branch2 still has 1 commit relative to main (the amended one)
		branch2CommitsData, err := s.Engine.GetAllCommits(t.Context(), s.Engine.GetBranch("branch2"))
		branch2Commits := branch2CommitsData.Subjects()
		require.NoError(t, err)
		require.Len(t, branch2Commits, 1)
		require.Equal(t, "amended commit", branch2Commits[0])
	})

	t.Run("moves branch across stacks without pulling old parent's commits", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		// Stack 1: main -> branchA1 -> branchA2
		s.Checkout("main").CreateBranch("branchA1").Commit("commit A1")
		branchA1Commit, _ := s.Scene.Repo.GetRevision("HEAD")
		s.TrackBranch("branchA1", "main")

		s.Checkout("branchA1").CreateBranch("branchA2").Commit("commit A2")
		s.TrackBranch("branchA2", "branchA1")

		// Stack 2: main -> branchB1
		s.Checkout("main").CreateBranch("branchB1").Commit("commit B1")
		s.TrackBranch("branchB1", "main")

		// Move branchA2 from branchA1 to branchB1
		err := Action(t.Context(), deps(s), Options{
			Source: "branchA2",
			Onto:   "branchB1",
		}, nil)
		require.NoError(t, err)

		// Verify branchA2 only has its own commit relative to branchB1
		// branchA1's commit should NOT be in branchA2's history relative to branchB1
		branchA2Commits, err := s.Engine.GetCommitIDs(t.Context(), s.Engine.GetBranch("branchA2"))
		require.NoError(t, err)

		require.Len(t, branchA2Commits, 1, "branchA2 should only have 1 commit after move")
		require.NotEqual(t, branchA1Commit, branchA2Commits[0], "branchA1's commit should not be in branchA2")

		// Verify the commit message matches
		branchA2MessagesData, err := s.Engine.GetAllCommits(t.Context(), s.Engine.GetBranch("branchA2"))
		branchA2Messages := branchA2MessagesData.Subjects()
		require.NoError(t, err)
		require.Equal(t, "commit A2", branchA2Messages[0])
	})

	t.Run("moving middle branch to trunk does not affect downstack branches", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		// Create a linear stack: main -> A -> B -> C
		s.Checkout("main").CreateBranch("branchA").Commit("commit A")
		s.TrackBranch("branchA", "main")

		s.Checkout("branchA").CreateBranch("branchB").Commit("commit B")
		s.TrackBranch("branchB", "branchA")

		s.Checkout("branchB").CreateBranch("branchC").Commit("commit C")
		s.TrackBranch("branchC", "branchB")

		// Move branchB from branchA to main (middle branch to trunk)
		err := Action(t.Context(), deps(s), Options{
			Source: "branchB",
			Onto:   "main",
		}, nil)
		require.NoError(t, err)

		// Verify branchB only has its own commit (not A's commit)
		branchBCommitsData, err := s.Engine.GetAllCommits(t.Context(), s.Engine.GetBranch("branchB"))
		branchBCommits := branchBCommitsData.Subjects()
		require.NoError(t, err)
		require.Len(t, branchBCommits, 1, "branchB should only have 1 commit after move")
		require.Equal(t, "commit B", branchBCommits[0])

		// CRITICAL: Verify branchA is NOT merged into main
		// This is the bug we're testing - moving B to main should NOT cause A to appear merged
		mergedIntoMain, err := s.Git.IsMerged(s.Context.Context, "branchA", "main")
		require.NoError(t, err)
		require.False(t, mergedIntoMain, "branchA should NOT be merged into main after moving branchB")

		// Verify branchA still has its own commit
		branchACommitsData, err := s.Engine.GetAllCommits(t.Context(), s.Engine.GetBranch("branchA"))
		branchACommits := branchACommitsData.Subjects()
		require.NoError(t, err)
		require.Len(t, branchACommits, 1, "branchA should still have 1 commit")
		require.Equal(t, "commit A", branchACommits[0])

		// Verify branchC still has branchB as parent and its own commit
		branchCParent := s.Engine.GetBranch("branchC").Parent()
		require.NotNil(t, branchCParent)
		require.Equal(t, "branchB", branchCParent.Name())

		branchCCommitsData, err := s.Engine.GetAllCommits(t.Context(), s.Engine.GetBranch("branchC"))
		branchCCommits := branchCCommitsData.Subjects()
		require.NoError(t, err)
		require.Len(t, branchCCommits, 1, "branchC should have 1 commit")
		require.Equal(t, "commit C", branchCCommits[0])
	})

	t.Run("interactive cancel does not move", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
				"branch2": "branch1",
			})

		h := &interactiveTestHandler{proceed: false}
		err := Action(t.Context(), deps(s), Options{
			Source: "branch2",
			Onto:   "main",
		}, h)
		require.NoError(t, err)
		require.Equal(t, 1, h.prompts, "user should have been prompted")

		// Branch should still be parented to branch1 — the move was canceled.
		parent := s.Engine.GetBranch("branch2").Parent()
		require.NotNil(t, parent)
		require.Equal(t, "branch1", parent.Name())
	})

	t.Run("interactive proceed on conflict enters conflict workflow", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()

		// Restack invokes git commit without stripping global config, so any
		// signing requirement from the host env (e.g. a sandbox key) breaks
		// the rebase mid-test. Local config wins so this is safe in CI too.
		s.RunGit("config", "commit.gpgsign", "false")
		s.RunGit("config", "tag.gpgsign", "false")

		// branch1: change conflict.txt
		s.Checkout("main").
			CreateBranch("branch1")
		writeAndCommit(t, s, "conflict.txt", "branch1 content\n", "branch1 change")
		s.TrackBranch("branch1", "main")

		// branch2 forks from main with a conflicting change to the same file
		s.Checkout("main").
			CreateBranch("branch2")
		writeAndCommit(t, s, "conflict.txt", "branch2 content\n", "branch2 change")
		s.TrackBranch("branch2", "main")

		// Keep the new parent checked out elsewhere while the conflict is
		// resolved. Continue must not treat this sibling worktree as a reason
		// to abandon the interrupted rebase or fail its final checkout.
		sibling := filepath.Join(t.TempDir(), "branch1-sibling")
		s.RunGit("worktree", "add", sibling, "branch1")
		t.Cleanup(func() { _ = s.Scene.Repo.RunGitCommand("worktree", "remove", "--force", sibling) })

		// Attempt to move branch2 onto branch1 — this will conflict on conflict.txt.
		// The interactive handler opts to proceed and resolve manually.
		h := &interactiveTestHandler{proceed: true}
		err := Action(t.Context(), deps(s), Options{
			Source: "branch2",
			Onto:   "branch1",
		}, h)
		require.Error(t, err)
		require.Contains(t, err.Error(), "conflict")
		require.True(t, h.preview.HasConflicts, "preview should report a conflict")

		// Rebase must be in progress so the user can resolve.
		require.True(t, s.Git.IsRebaseInProgress(s.Context.Context),
			"rebase should be in progress after entering conflict workflow")

		// Continuation state should be persisted for `stackit continue` to pick up.
		cont, contErr := config.GetContinuationState(s.Scene.Dir)
		require.NoError(t, contErr)
		require.NotNil(t, cont)
		require.Equal(t, "branch2", cont.CurrentBranchOverride)

		// Parent metadata is updated even though the rebase is incomplete.
		parent := s.Engine.GetBranch("branch2").Parent()
		require.NotNil(t, parent)
		require.Equal(t, "branch1", parent.Name())

		// Resolve the conflict (take incoming) and continue.
		require.NoError(t, s.Scene.Repo.ResolveMergeConflicts())
		require.NoError(t, s.Scene.Repo.MarkMergeConflictsAsResolved())

		require.NoError(t, actions.ContinueAction(t.Context(), actiondeps.Continue(s.Context), actions.ContinueOptions{}))
		require.False(t, s.Git.IsRebaseInProgress(s.Context.Context),
			"rebase should be complete after stackit continue")
	})
}

func TestMoveMarksBranchesForPRBodyUpdate(t *testing.T) {
	t.Parallel()

	needsPRUpdate := func(t *testing.T, s *scenario.Scenario, branch string) bool {
		t.Helper()
		meta, err := s.Metadata.ReadLocalMetadata(t.Context(), branch).One()
		require.NoError(t, err)
		return meta != nil && meta.NeedsPRBodyUpdate
	}

	t.Run("marks moved branch and old parent for PR body update", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"feature-a": "main",
				"feature-b": "feature-a",
			})

		require.False(t, needsPRUpdate(t, s, "feature-a"))
		require.False(t, needsPRUpdate(t, s, "feature-b"))

		require.NoError(t, Action(t.Context(), deps(s), Options{Source: "feature-b", Onto: "main"}, nil))

		require.True(t, needsPRUpdate(t, s, "feature-b"), "moved branch should be marked")
		require.True(t, needsPRUpdate(t, s, "feature-a"), "old parent should be marked")
	})

	t.Run("does not mark trunk as old parent", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"feature-a": "main",
				"feature-b": "main",
			})

		// Move feature-b (parented to trunk) onto feature-a.
		require.NoError(t, Action(t.Context(), deps(s), Options{Source: "feature-b", Onto: "feature-a"}, nil))

		require.True(t, needsPRUpdate(t, s, "feature-b"), "moved branch should be marked")
		require.False(t, needsPRUpdate(t, s, "feature-a"), "new parent (not old) should not be marked")
	})

	t.Run("marks old non-trunk parent when moving off it", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"feature-a": "main",
				"feature-b": "feature-a",
				"feature-c": "feature-b",
			})

		// Move feature-c from feature-b to feature-a.
		require.NoError(t, Action(t.Context(), deps(s), Options{Source: "feature-c", Onto: "feature-a"}, nil))

		require.True(t, needsPRUpdate(t, s, "feature-c"), "moved branch should be marked")
		require.True(t, needsPRUpdate(t, s, "feature-b"), "old parent should be marked")
		require.False(t, needsPRUpdate(t, s, "feature-a"), "new parent should not be marked")
	})
}

// commitsReadFailingEngine fails every commit read so tests can check that a
// preview never stands in an empty commit list for a git failure.
type commitsReadFailingEngine struct {
	Engine
}

var errCommitsRead = errors.New("commit read failed")

func (commitsReadFailingEngine) GetAllCommits(context.Context, engine.Branch) (git.Commits, error) {
	return nil, errCommitsRead
}

func TestMoveSurfacesCommitReadFailures(t *testing.T) {
	t.Parallel()

	newDeps := func(t *testing.T) (Deps, *scenario.Scenario) {
		t.Helper()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"branch1": "main",
				"branch2": "branch1",
			})
		d := deps(s)
		d.Engine = commitsReadFailingEngine{Engine: d.Engine}
		return d, s
	}

	t.Run("dry run fails instead of reporting no commits", func(t *testing.T) {
		t.Parallel()
		d, _ := newDeps(t)
		err := Action(t.Context(), d, Options{Source: "branch2", Onto: "main", DryRun: true}, nil)
		require.ErrorIs(t, err, errCommitsRead)
	})

	t.Run("interactive confirm fails before prompting", func(t *testing.T) {
		t.Parallel()
		d, s := newDeps(t)
		h := &interactiveTestHandler{proceed: true}
		err := Action(t.Context(), d, Options{Source: "branch2", Onto: "main"}, h)
		require.ErrorIs(t, err, errCommitsRead)
		require.Zero(t, h.prompts, "user must not confirm a preview with missing commits")

		parent := s.Engine.GetBranch("branch2").Parent()
		require.NotNil(t, parent)
		require.Equal(t, "branch1", parent.Name())
	})
}
