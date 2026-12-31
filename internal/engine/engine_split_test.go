package engine_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestApplySplitToCommits(t *testing.T) {
	t.Parallel()

	t.Run("creates branches at specified commit points", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.BasicSceneSetup)
		repo := scene.Repo

		// Create a stack: main -> feature
		err := repo.CreateChangeAndCommit("file1 content", "file1")
		require.NoError(t, err)

		eng, err := engine.NewEngine(t.Context(), engine.Options{
			RepoRoot: scene.Dir,
			Trunk:    "main",
		})
		require.NoError(t, err)

		// Create feature branch with 3 commits on top of main
		err = repo.CheckoutBranch("main")
		require.NoError(t, err)
		err = repo.CreateBranch("feature")
		require.NoError(t, err)
		err = repo.CheckoutBranch("feature")
		require.NoError(t, err)

		err = repo.CreateChangeAndCommit("c1", "file1")
		require.NoError(t, err)
		err = repo.CreateChangeAndCommit("c2", "file2")
		require.NoError(t, err)
		err = repo.CreateChangeAndCommit("c3", "file3")
		require.NoError(t, err)

		// Track feature branch
		err = eng.TrackBranch(t.Context(), "feature", "main")
		require.NoError(t, err)

		// Detach before split to avoid "used by worktree" error
		featureSHA, err := repo.GetBranchSHA("feature")
		require.NoError(t, err)
		err = repo.CheckoutDetached(featureSHA)
		require.NoError(t, err)

		// Split feature into branch1 (c1), branch2 (c2), feature (c3)
		opts := engine.ApplySplitOptions{
			BranchToSplit: "feature",
			BranchNames:   []string{"branch1", "branch2", "feature"},
			BranchPoints:  []int{0, 1, 2}, // Will be reversed to [2, 1, 0]
		}

		err = eng.ApplySplitToCommits(t.Context(), opts)
		require.NoError(t, err)

		// Verify branches
		testhelpers.ExpectBranches(t, repo, []string{"main", "branch1", "branch2", "feature"})

		// Verify parent relationships using public API
		branch1 := eng.GetBranch("branch1")
		parent1 := branch1.Parent()
		require.NotNil(t, parent1)
		require.Equal(t, "main", parent1.Name())

		branch2 := eng.GetBranch("branch2")
		parent2 := branch2.Parent()
		require.NotNil(t, parent2)
		require.Equal(t, "branch1", parent2.Name())

		feature := eng.GetBranch("feature")
		parentFeature := feature.Parent()
		require.NotNil(t, parentFeature)
		require.Equal(t, "branch2", parentFeature.Name())

		// Verify commit counts
		// branch1 should have 1 commit from main (c1)
		count, err := repo.GetCommitCount("main", "branch1")
		require.NoError(t, err)
		require.Equal(t, 1, count)

		// branch2 should have 1 commit from branch1 (c2)
		count, err = repo.GetCommitCount("branch1", "branch2")
		require.NoError(t, err)
		require.Equal(t, 1, count)

		// feature should have 1 commit from branch2 (c3)
		count, err = repo.GetCommitCount("branch2", "feature")
		require.NoError(t, err)
		require.Equal(t, 1, count)
	})

	t.Run("successfully applies split when branch ref is updated after new commits", func(t *testing.T) {
		t.Parallel()
		// This test simulates what split --by-hunk does:
		// 1. Start with feature branch
		// 2. Create new commits in detached HEAD (on top of main)
		// 3. Update feature branch ref to point to the new tip
		// 4. Apply split

		scene := testhelpers.NewSceneParallel(t, testhelpers.BasicSceneSetup)
		repo := scene.Repo

		// Trunk commit
		err := repo.CreateChangeAndCommit("initial", "file")
		require.NoError(t, err)

		eng, err := engine.NewEngine(t.Context(), engine.Options{
			RepoRoot: scene.Dir,
			Trunk:    "main",
		})
		require.NoError(t, err)

		// Original feature branch
		err = repo.CreateBranch("feature")
		require.NoError(t, err)
		err = eng.TrackBranch(t.Context(), "feature", "main")
		require.NoError(t, err)

		// Detach and create new commits (simulating splitByHunk)
		mainSHA, err := repo.GetBranchSHA("main")
		require.NoError(t, err)
		err = repo.CheckoutDetached(mainSHA)
		require.NoError(t, err)

		err = repo.CreateChangeAndCommit("new c1", "file1")
		require.NoError(t, err)
		c1SHA, _ := repo.CurrentSHA()

		err = repo.CreateChangeAndCommit("new c2", "file2")
		require.NoError(t, err)
		c2SHA, _ := repo.CurrentSHA()

		// Update feature ref to point to the new tip (the fix!)
		err = git.NewRunnerWithPath(scene.Dir, nil).UpdateBranchRef(t.Context(), "feature", c2SHA)
		require.NoError(t, err)

		// Apply split
		opts := engine.ApplySplitOptions{
			BranchToSplit: "feature",
			BranchNames:   []string{"branch1", "feature"},
			BranchPoints:  []int{0, 1}, // Will be reversed to [1, 0]
		}

		err = eng.ApplySplitToCommits(t.Context(), opts)
		require.NoError(t, err)

		// Verify branch1 points to c1 and feature points to c2
		b1SHA, err := repo.GetBranchSHA("branch1")
		require.NoError(t, err)
		require.Equal(t, c1SHA, b1SHA)

		fSHA, err := repo.GetBranchSHA("feature")
		require.NoError(t, err)
		require.Equal(t, c2SHA, fSHA)
	})

	t.Run("validates branch names and points match", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.BasicSceneSetup)
		eng, err := engine.NewEngine(t.Context(), engine.Options{
			RepoRoot: scene.Dir,
			Trunk:    "main",
		})
		require.NoError(t, err)

		opts := engine.ApplySplitOptions{
			BranchToSplit: "feature",
			BranchNames:   []string{"branch1"}, // 1 name
			BranchPoints:  []int{0, 1},         // 2 points
		}

		err = eng.ApplySplitToCommits(t.Context(), opts)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid number of branch names")
	})

	t.Run("fails when branch has no parent", func(t *testing.T) {
		t.Parallel()
		t.Skip("Requires engine with metadata setup")
	})

	t.Run("successfully applies split with valid inputs", func(t *testing.T) {
		t.Parallel()
		t.Skip("Requires full git repository and engine setup")
	})

	t.Run("creates sibling branches when AsSibling is true", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.BasicSceneSetup)
		repo := scene.Repo

		// Create a stack: main -> feature
		err := repo.CreateChangeAndCommit("file1 content", "file1")
		require.NoError(t, err)

		eng, err := engine.NewEngine(t.Context(), engine.Options{
			RepoRoot: scene.Dir,
			Trunk:    "main",
		})
		require.NoError(t, err)

		// Create feature branch with 3 commits on top of main
		err = repo.CheckoutBranch("main")
		require.NoError(t, err)
		err = repo.CreateBranch("feature")
		require.NoError(t, err)
		err = repo.CheckoutBranch("feature")
		require.NoError(t, err)

		err = repo.CreateChangeAndCommit("c1", "file1")
		require.NoError(t, err)
		err = repo.CreateChangeAndCommit("c2", "file2")
		require.NoError(t, err)
		err = repo.CreateChangeAndCommit("c3", "file3")
		require.NoError(t, err)

		// Track feature branch
		err = eng.TrackBranch(t.Context(), "feature", "main")
		require.NoError(t, err)

		// Detach before split to avoid "used by worktree" error
		featureSHA, err := repo.GetBranchSHA("feature")
		require.NoError(t, err)
		err = repo.CheckoutDetached(featureSHA)
		require.NoError(t, err)

		// Split feature into branch1 (c1), branch2 (c2), feature (c3) as siblings
		opts := engine.ApplySplitOptions{
			BranchToSplit: "feature",
			BranchNames:   []string{"branch1", "branch2", "feature"},
			BranchPoints:  []int{0, 1, 2},
			AsSibling:     true, // All branches should be siblings (same parent)
		}

		err = eng.ApplySplitToCommits(t.Context(), opts)
		require.NoError(t, err)

		// Verify branches exist
		testhelpers.ExpectBranches(t, repo, []string{"main", "branch1", "branch2", "feature"})

		// Verify ALL branches have main as parent (siblings)
		branch1 := eng.GetBranch("branch1")
		parent1 := branch1.Parent()
		require.NotNil(t, parent1)
		require.Equal(t, "main", parent1.Name(), "branch1 should have main as parent")

		branch2 := eng.GetBranch("branch2")
		parent2 := branch2.Parent()
		require.NotNil(t, parent2)
		require.Equal(t, "main", parent2.Name(), "branch2 should have main as parent (sibling)")

		feature := eng.GetBranch("feature")
		parentFeature := feature.Parent()
		require.NotNil(t, parentFeature)
		require.Equal(t, "main", parentFeature.Name(), "feature should have main as parent (sibling)")
	})

	t.Run("rejects sibling splits below a non-trunk branch in linear mode", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.BasicSceneSetup)
		repo := scene.Repo

		require.NoError(t, repo.CreateChangeAndCommit("main content", "mainfile"))
		require.NoError(t, repo.CreateBranch("base"))
		require.NoError(t, repo.CheckoutBranch("base"))
		require.NoError(t, repo.CreateChangeAndCommit("base content", "basefile"))
		require.NoError(t, repo.CreateBranch("feature"))
		require.NoError(t, repo.CheckoutBranch("feature"))
		require.NoError(t, repo.CreateChangeAndCommit("first commit", "file1"))
		require.NoError(t, repo.CreateChangeAndCommit("second commit", "file2"))

		eng, err := engine.NewEngine(t.Context(), engine.Options{
			RepoRoot:     scene.Dir,
			Trunk:        "main",
			LinearStacks: true,
		})
		require.NoError(t, err)
		require.NoError(t, eng.TrackBranch(t.Context(), "base", "main"))
		require.NoError(t, eng.TrackBranch(t.Context(), "feature", "base"))

		featureSHA, err := repo.GetBranchSHA("feature")
		require.NoError(t, err)
		require.NoError(t, repo.CheckoutDetached(featureSHA))

		err = eng.ApplySplitToCommits(t.Context(), engine.ApplySplitOptions{
			BranchToSplit: "feature",
			BranchNames:   []string{"first", "feature"},
			BranchPoints:  []int{0, 1},
			AsSibling:     true,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "linear stacks are enabled")
		testhelpers.ExpectBranches(t, repo, []string{"main", "base", "feature"})
	})

	t.Run("sibling mode reparents children to last branch", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.BasicSceneSetup)
		repo := scene.Repo

		// Setup main
		err := repo.CreateChangeAndCommit("main content", "mainfile")
		require.NoError(t, err)

		eng, err := engine.NewEngine(t.Context(), engine.Options{
			RepoRoot: scene.Dir,
			Trunk:    "main",
		})
		require.NoError(t, err)

		// Create feature branch with 2 commits
		err = repo.CheckoutBranch("main")
		require.NoError(t, err)
		err = repo.CreateBranch("feature")
		require.NoError(t, err)
		err = repo.CheckoutBranch("feature")
		require.NoError(t, err)

		err = repo.CreateChangeAndCommit("c1", "file1")
		require.NoError(t, err)
		err = repo.CreateChangeAndCommit("c2", "file2")
		require.NoError(t, err)

		// Track feature
		err = eng.TrackBranch(t.Context(), "feature", "main")
		require.NoError(t, err)

		// Create a child branch of feature
		err = repo.CreateBranch("child")
		require.NoError(t, err)
		err = repo.CheckoutBranch("child")
		require.NoError(t, err)
		err = repo.CreateChangeAndCommit("child content", "childfile")
		require.NoError(t, err)

		err = eng.TrackBranch(t.Context(), "child", "feature")
		require.NoError(t, err)

		// Detach before split
		childSHA, err := repo.GetBranchSHA("child")
		require.NoError(t, err)
		err = repo.CheckoutDetached(childSHA)
		require.NoError(t, err)

		// Split feature into branch1 (c1) and feature (c2) as siblings
		opts := engine.ApplySplitOptions{
			BranchToSplit: "feature",
			BranchNames:   []string{"branch1", "feature"},
			BranchPoints:  []int{0, 1},
			AsSibling:     true,
		}

		err = eng.ApplySplitToCommits(t.Context(), opts)
		require.NoError(t, err)

		// Verify branches are siblings (both have main as parent)
		branch1 := eng.GetBranch("branch1")
		require.Equal(t, "main", branch1.Parent().Name())

		feature := eng.GetBranch("feature")
		require.Equal(t, "main", feature.Parent().Name())

		// Verify child is still on feature (the last branch in the list)
		child := eng.GetBranch("child")
		require.Equal(t, "feature", child.Parent().Name())
	})
}

// A split that drops the original name reparents its children and deletes it.
// Both steps take the engine lock, so running them while already holding it
// would hang here instead of failing.
func TestApplySplitToCommitsDropsOriginalName(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		withChild bool
		linear    bool
	}{
		{name: "without children"},
		{name: "reparents children to the last branch", withChild: true},
		{name: "keeps a linear stack linear", withChild: true, linear: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("base", "feature")
			s.CommitChange("second.txt", "second feature commit")
			if tt.withChild {
				s.CreateBranch("child").CommitChange("child.txt", "child change").TrackBranch("child", "feature")
			}
			repo := s.Scene.Repo
			featureSHA, err := repo.GetBranchSHA("feature")
			require.NoError(t, err)
			require.NoError(t, repo.CheckoutDetached(featureSHA))

			eng, err := engine.NewEngine(t.Context(), engine.Options{
				RepoRoot:     s.Scene.Dir,
				Trunk:        "main",
				LinearStacks: tt.linear,
			})
			require.NoError(t, err)
			require.NoError(t, eng.ApplySplitToCommits(t.Context(), engine.ApplySplitOptions{
				BranchToSplit: "feature",
				BranchNames:   []string{"first", "second"},
				BranchPoints:  []int{0, 1},
			}))

			want := []string{"main", "base", "first", "second"}
			require.Equal(t, "base", eng.GetBranch("first").Parent().Name())
			require.Equal(t, "first", eng.GetBranch("second").Parent().Name())
			if tt.withChild {
				want = append(want, "child")
				require.Equal(t, "second", eng.GetBranch("child").Parent().Name())
				count, err := repo.GetCommitCount("second", "child")
				require.NoError(t, err)
				require.Equal(t, 1, count)
			}
			testhelpers.ExpectBranches(t, repo, want)
			require.Equal(t, "second", eng.CurrentBranch(t.Context()).Name())
		})
	}
}

// Test helper functions

func TestContains(t *testing.T) {
	t.Parallel()

	// Test slices.Contains used in ApplySplitToCommits
	require.True(t, slices.Contains([]string{"a", "b", "c"}, "b"))
	require.False(t, slices.Contains([]string{"a", "b", "c"}, "d"))
	require.False(t, slices.Contains([]string{}, "a"))
}
