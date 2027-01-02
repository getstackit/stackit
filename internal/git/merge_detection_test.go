package git_test

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

func TestIsMerged(t *testing.T) {
	t.Parallel()

	t.Run("returns false for unmerged branch", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)

		// Create branch
		err := scene.Repo.CreateAndCheckoutBranch("branch1")
		require.NoError(t, err)
		err = scene.Repo.CreateChangeAndCommit("branch1 change", "b1")
		require.NoError(t, err)
		err = scene.Repo.CheckoutBranch("main")
		require.NoError(t, err)

		// Initialize git repo
		runner := git.NewRunnerWithPath(scene.Repo.Dir, nil)

		// Branch is not merged
		merged, err := runner.IsMerged(t.Context(), "branch1", "main")
		require.NoError(t, err)
		require.False(t, merged)
	})

	t.Run("returns true for merged branch", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)

		// Create branch
		err := scene.Repo.CreateAndCheckoutBranch("branch1")
		require.NoError(t, err)
		err = scene.Repo.CreateChangeAndCommit("branch1 change", "b1")
		require.NoError(t, err)

		// Merge branch into main
		err = scene.Repo.CheckoutBranch("main")
		require.NoError(t, err)
		err = scene.Repo.MergeBranch("main", "branch1")
		require.NoError(t, err)

		// Initialize git repo
		runner := git.NewRunnerWithPath(scene.Repo.Dir, nil)

		// Branch should be merged
		merged, err := runner.IsMerged(t.Context(), "branch1", "main")
		require.NoError(t, err)
		require.True(t, merged)
	})

	t.Run("returns true for rebase-merged branch", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)

		err := scene.Repo.CreateAndCheckoutBranch("branch1")
		require.NoError(t, err)
		err = scene.Repo.CreateChangeAndCommit("branch1 change 1", "b1")
		require.NoError(t, err)
		err = scene.Repo.CreateChangeAndCommit("branch1 change 2", "b2")
		require.NoError(t, err)

		commitsOutput, err := scene.Repo.RunGitCommandAndGetOutput("rev-list", "--reverse", "main..branch1")
		require.NoError(t, err)
		commits := strings.Fields(commitsOutput)
		require.Len(t, commits, 2)

		err = scene.Repo.CheckoutBranch("main")
		require.NoError(t, err)
		err = scene.Repo.CreateChangeAndCommit("unrelated trunk change", "trunk")
		require.NoError(t, err)
		for _, commit := range commits {
			err = scene.Repo.RunGitCommand("cherry-pick", commit)
			require.NoError(t, err)
		}

		runner := git.NewRunnerWithPath(scene.Repo.Dir, nil)
		merged, err := runner.IsMerged(t.Context(), "branch1", "main")
		require.NoError(t, err)
		require.True(t, merged)
	})

	// A multi-commit squash matches no individual branch commit, so the cheap
	// per-commit IsMerged cannot see it — only the aggregate-patch-id
	// IsSquashMerged can. This split keeps the expensive scan off the hot
	// IsMerged path.
	t.Run("multi-commit squash: IsMerged false, IsSquashMerged true", func(t *testing.T) {
		t.Parallel()
		scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)

		err := scene.Repo.CreateAndCheckoutBranch("branch1")
		require.NoError(t, err)
		err = scene.Repo.CreateChangeAndCommit("v1", "feature")
		require.NoError(t, err)
		err = scene.Repo.CreateChangeAndCommit("v1\nv2", "feature")
		require.NoError(t, err)

		err = scene.Repo.CheckoutBranch("main")
		require.NoError(t, err)
		err = scene.Repo.CreateChangeAndCommit("unrelated trunk change", "trunk")
		require.NoError(t, err)
		err = scene.Repo.RunGitCommand("merge", "--squash", "branch1")
		require.NoError(t, err)
		err = scene.Repo.RunGitCommand("commit", "-m", "squash branch1")
		require.NoError(t, err)

		runner := git.NewRunnerWithPath(scene.Repo.Dir, nil)

		merged, err := runner.IsMerged(t.Context(), "branch1", "main")
		require.NoError(t, err)
		require.False(t, merged, "cheap IsMerged must not detect a multi-commit squash")

		squashMerged, err := runner.IsSquashMerged(t.Context(), "branch1", "main", git.NewSquashMergeCache())
		require.NoError(t, err)
		require.True(t, squashMerged, "IsSquashMerged must detect the aggregate squash")
	})
}

type captureGitLogger struct {
	mu    sync.Mutex
	debug []string
}

func (l *captureGitLogger) Debug(msg string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.debug = append(l.debug, fmt.Sprintf(msg, args...))
}

func (l *captureGitLogger) Info(string, ...any) {}

func (l *captureGitLogger) countDebugContaining(needle string) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	count := 0
	for _, line := range l.debug {
		if strings.Contains(line, needle) {
			count++
		}
	}
	return count
}

func TestIsSquashMergedCachesTargetCommitPatchIDs(t *testing.T) {
	t.Parallel()

	scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)

	err := scene.Repo.CreateAndCheckoutBranch("branch1")
	require.NoError(t, err)
	err = scene.Repo.CreateChangeAndCommit("branch1 change", "branch1")
	require.NoError(t, err)

	err = scene.Repo.CheckoutBranch("main")
	require.NoError(t, err)
	err = scene.Repo.CreateAndCheckoutBranch("branch2")
	require.NoError(t, err)
	err = scene.Repo.CreateChangeAndCommit("branch2 change", "branch2")
	require.NoError(t, err)

	err = scene.Repo.CheckoutBranch("main")
	require.NoError(t, err)
	for _, name := range []string{"target1", "target2", "target3"} {
		err = scene.Repo.CreateChangeAndCommit(name+" change", name)
		require.NoError(t, err)
	}

	logger := &captureGitLogger{}
	runner := git.NewRunnerWithPath(scene.Repo.Dir, logger)

	cache := git.NewSquashMergeCache()
	merged, err := runner.IsSquashMerged(t.Context(), "branch1", "main", cache)
	require.NoError(t, err)
	require.False(t, merged)

	merged, err = runner.IsSquashMerged(t.Context(), "branch2", "main", cache)
	require.NoError(t, err)
	require.False(t, merged)

	require.Equal(t, 1, logger.countDebugContaining("git show "))
	require.Equal(t, 3, logger.countDebugContaining("git patch-id --stable"), "two branch patches and one shared batch")
}

func TestIsSquashMergedSkipsMissingPatches(t *testing.T) {
	t.Parallel()
	s := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
	require.NoError(t, s.Repo.CreateAndCheckoutBranch("feature"))
	require.NoError(t, s.Repo.CreateChangeAndCommit("one", "feature"))
	require.NoError(t, s.Repo.CreateChangeAndCommit("two", "feature"))
	require.NoError(t, s.Repo.CheckoutBranch("main"))
	require.NoError(t, s.Repo.CreateChangeAndCommit("before", "before"))
	require.NoError(t, s.Repo.RunGitCommand("merge", "--squash", "feature"))
	require.NoError(t, s.Repo.RunGitCommand("commit", "-m", "squash"))
	require.NoError(t, s.Repo.CreateAndCheckoutBranch("side"))
	require.NoError(t, s.Repo.CreateChangeAndCommit("side", "side"))
	require.NoError(t, s.Repo.CheckoutBranch("main"))
	require.NoError(t, s.Repo.RunGitCommand("commit", "--allow-empty", "-m", "empty"))
	require.NoError(t, s.Repo.RunGitCommand("merge", "--no-edit", "side"))

	runner := git.NewRunnerWithPath(s.Dir, nil)
	cache := git.NewSquashMergeCache()
	merged, err := runner.IsSquashMerged(t.Context(), "feature", "main", cache)
	require.NoError(t, err)
	require.True(t, merged)
	// The commit before the squash must still have its own cached ID.
	merged, err = runner.IsSquashMerged(t.Context(), "feature", "main~3", cache)
	require.NoError(t, err)
	require.False(t, merged)
}

func TestIsSquashMergedWindow(t *testing.T) {
	t.Parallel()
	s := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
	require.NoError(t, s.Repo.CreateAndCheckoutBranch("feature"))
	require.NoError(t, s.Repo.CreateChangeAndCommit("change", "feature"))
	require.NoError(t, s.Repo.CheckoutBranch("main"))
	require.NoError(t, s.Repo.RunGitCommand("merge", "--squash", "feature"))
	require.NoError(t, s.Repo.RunGitCommand("commit", "-m", "squash"))

	// Build the whole scan window in one process.
	var input strings.Builder
	for i := range 200 {
		input.WriteString("commit refs/heads/history\ncommitter Test <test@example.com> 1700000000 +0000\ndata 4\nnext\n")
		if i == 0 {
			input.WriteString("from refs/heads/main\n")
		}
		fmt.Fprintf(&input, "M 100644 inline unrelated\ndata 3\n%03d\n\n", i)
	}
	cmd := exec.CommandContext(t.Context(), "git", "fast-import", "--quiet")
	cmd.Dir = s.Dir
	cmd.Stdin = strings.NewReader(input.String())
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	logger := &captureGitLogger{}
	runner := git.NewRunnerWithPath(s.Dir, logger)
	cache := git.NewSquashMergeCache()
	merged, err := runner.IsSquashMerged(t.Context(), "feature", "history", cache)
	require.NoError(t, err)
	require.False(t, merged, "squash is 201st")
	merged, err = runner.IsSquashMerged(t.Context(), "feature", "history~1", cache)
	require.NoError(t, err)
	require.True(t, merged, "squash is 200th")
	require.LessOrEqual(t, logger.countDebugContaining("git show "), 8)
}
