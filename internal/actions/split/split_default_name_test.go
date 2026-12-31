package split_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/actions/split"
	"github.com/getstackit/stackit/internal/app/actiondeps"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// defaultNameHandler stages every hunk and accepts the suggested branch name.
// Any prompt it does not implement panics on the nil embedded interface.
type defaultNameHandler struct {
	split.InteractiveHandler
}

func (defaultNameHandler) Start(string, split.Style)                          {}
func (defaultNameHandler) OnStep(split.Step, handler.StepStatus, string)      {}
func (defaultNameHandler) OnBranchCreated(string)                             {}
func (defaultNameHandler) Complete(split.ActionResult)                        {}
func (defaultNameHandler) Cleanup()                                           {}
func (defaultNameHandler) IsInteractive() bool                                { return true }
func (defaultNameHandler) PromptEditCommitMessage() (bool, error)             { return false, nil }
func (defaultNameHandler) PromptSelectHunks(h []git.Hunk) ([]git.Hunk, error) { return h, nil }
func (defaultNameHandler) PromptBranchName(name string, _ []string, _ *engine.BranchSet, _ string) (string, error) {
	return name, nil
}

// Accepting the suggested name drops the original branch, which used to hang.
func TestInteractiveHunkSplitWithDefaultName(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.CommitChange("shared", "initial")
	s.CreateBranch("feature").CommitChange("shared", "feature change")
	s.CreateBranch("child").CommitChange("child", "child change")
	s.TrackBranch("feature", "main").TrackBranch("child", "feature")
	s.Checkout("feature").Rebuild()

	require.NoError(t, split.Action(t.Context(), split.Deps{
		Engine:       s.Context.Engine,
		MutationDeps: actiondeps.Mutation(s.Context),
		Prompts:      s.Context.Prompts(),
	}, split.Options{Style: split.StyleHunk}, defaultNameHandler{}))

	testhelpers.ExpectBranches(t, s.Scene.Repo, []string{"main", "feature_split", "child"})
	s.ExpectBranch("feature_split").ExpectStackStructure(map[string]string{
		"feature_split": "main",
		"child":         "feature_split",
	})
	count, err := s.Scene.Repo.GetCommitCount("feature_split", "child")
	require.NoError(t, err)
	require.Equal(t, 1, count, "the child must keep only its own commit")
}
