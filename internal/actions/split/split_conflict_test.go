package split_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/actions/split"
	"github.com/getstackit/stackit/internal/app/actiondeps"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// stageAllHandler puts every change in one commit that keeps the branch name.
// Any prompt it does not implement panics on the nil embedded interface.
type stageAllHandler struct {
	split.InteractiveHandler
}

func (stageAllHandler) Start(string, split.Style)                          {}
func (stageAllHandler) OnStep(split.Step, handler.StepStatus, string)      {}
func (stageAllHandler) OnBranchCreated(string)                             {}
func (stageAllHandler) Cleanup()                                           {}
func (stageAllHandler) IsInteractive() bool                                { return true }
func (stageAllHandler) PromptEditCommitMessage() (bool, error)             { return false, nil }
func (stageAllHandler) PromptSelectHunks(h []git.Hunk) ([]git.Hunk, error) { return h, nil }
func (stageAllHandler) PromptBranchName(_ string, _ []string, _ *engine.BranchSet, original string) (string, error) {
	return original, nil
}

// The interactive path must leave a restack conflict for `stackit continue`,
// like the --patch paths covered in internal/integration/split_test.go.
func TestInteractiveHunkSplitKeepsRestackConflict(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.CommitChange("shared", "initial")
	s.CreateBranch("feature").CommitChange("feature", "feature")
	s.CreateBranch("child").CommitChange("shared", "child")
	s.TrackBranch("feature", "main").TrackBranch("child", "feature")
	s.Checkout("feature").CommitChange("shared", "conflicting feature change").Rebuild()

	err := split.Action(t.Context(), split.Deps{
		Engine:       s.Context.Engine,
		MutationDeps: actiondeps.Mutation(s.Context),
		Prompts:      s.Context.Prompts(),
	}, split.Options{Style: split.StyleHunk}, stageAllHandler{})

	require.ErrorIs(t, err, errors.ErrConflictWorkflow)
	unmerged, err := s.Git.GetUnmergedFiles(t.Context())
	require.NoError(t, err)
	require.Len(t, unmerged, 1)
}
