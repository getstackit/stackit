package git_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

// Stackit matches git's stderr text, so captured git commands must run with
// untranslated messages whatever the user's locale.
func TestCapturedGitRunsWithUntranslatedMessages(t *testing.T) {
	t.Parallel()
	scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
	runner := git.NewRunnerWithPath(scene.Dir, nil)

	// A shell alias inherits git's environment, so it reports what git saw.
	out, err := runner.Run(t.Context(), "-c", "alias.showlocale=!printenv LANGUAGE LC_MESSAGES", "showlocale")
	require.NoError(t, err)
	require.Equal(t, "C\nC", out)
}
