package integration

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/testhelpers"
)

var stackTemplates string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "stackit-test-stacks-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	stackTemplates = dir
	m.Run()
}

// cachedStack builds a local stack once using the real CLI. Copy the whole
// repository, including snapshots and Stackit refs, so each test can mutate
// its copy independently. Remotes and linked worktrees need per-test paths.
func cachedStack(name string, build func(*testing.T) *TestShell) func(*testing.T) *TestShell {
	var once sync.Once
	var template string
	return func(t *testing.T) *TestShell {
		t.Helper()
		once.Do(func() {
			sh := build(t)
			dir := filepath.Join(stackTemplates, name)
			_, err := testhelpers.NewGitRepoFromTemplate(dir, sh.Dir())
			require.NoError(t, err)
			template = dir
		})
		require.NotEmpty(t, template, "failed to build %s stack template", name)
		return newLocalShell(t, testhelpers.NewSceneFromTemplate(t, template))
	}
}

// main -> a -> b -> c, with one independent change per branch.
var newLinearStackShell = cachedStack("linear", func(t *testing.T) *TestShell {
	return NewTestShellInProcess(t).CreateLinearStack3()
})

var newIndependentStackShell = cachedStack("independent", func(t *testing.T) *TestShell {
	return NewTestShellInProcess(t).CreateIndependentStack2()
})

func TestCachedStackIsolation(t *testing.T) {
	t.Parallel()
	first := newLinearStackShell(t)
	first.Checkout("b").Write("extra", "staged")
	first.Git("branch -D c")

	second := newLinearStackShell(t)
	second.OnBranch("c").HasBranches("main", "a", "b", "c").ExpectBranchParent("c", "b")
	require.Empty(t, second.Git("status --porcelain").Output())
	first.OnBranch("b").Git("status --porcelain").OutputContains("extra_test.txt")
}
