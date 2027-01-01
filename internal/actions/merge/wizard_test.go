package merge_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/merge"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type previewHandler struct {
	merge.InteractiveHandler
	prompts       int
	confirmations int
}

func (h *previewHandler) PromptMergeType(bool, []string, []merge.MultiStackInfo) (merge.MergeType, error) {
	h.prompts++
	if h.prompts > 1 {
		return "", errors.ErrCanceled
	}
	return merge.MergeTypeStacks, nil
}
func (h *previewHandler) PromptStacks([]merge.MultiStackInfo) ([]string, error) {
	return []string{"web", "api"}, nil
}
func (h *previewHandler) PromptConfirm(string, bool) (bool, error) {
	h.confirmations++
	return false, errors.ErrBack
}

func TestWizardPreviewsMultipleStacksBeforeExecution(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
	s.CreateBranch("api").CommitChange("a", "api").TrackBranch("api", "main")
	s.Checkout("main")
	s.CreateBranch("web").CommitChange("b", "web").TrackBranch("web", "main")
	out := output.NewTestOutput()
	deps := merge.Deps{Engine: s.Engine, Out: out}
	h := &previewHandler{}
	require.NoError(t, merge.RunWizard(t.Context(), deps, h, merge.WizardOptions{DryRun: true}))
	require.Zero(t, h.confirmations)
	require.Contains(t, out.String(), "1. web")
	require.Contains(t, out.String(), "2. api")
	require.Contains(t, out.String(), "Dry run complete")
	require.Contains(t, out.String(), "Request auto-merge")
	h = &previewHandler{}
	require.ErrorIs(t, merge.RunWizard(t.Context(), deps, h, merge.WizardOptions{}), errors.ErrCanceled)
	require.Equal(t, 1, h.confirmations)
	require.Equal(t, 2, h.prompts)
	require.NotContains(t, out.String(), "Combining")
}

func TestWizardRefusesDependentWorktreeBeforePreview(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithStack(map[string]string{"api": "main"})
	s.CreateBranchFromQuiet("web", "api").TrackBranch("web", "main")
	require.NoError(t, s.Engine.SetBranchType(ctx, s.Engine.GetBranch("web"), git.BranchTypeWorktreeAnchor))
	require.NoError(t, s.Engine.SetWorktreeBase(ctx, "web", "api"))
	out := output.NewTestOutput()
	handler := &previewHandler{}
	err := merge.RunWizard(ctx, merge.Deps{Engine: s.Engine, Out: out}, handler, merge.WizardOptions{DryRun: true})
	require.ErrorContains(t, err, "worktree web depends on api")
	require.Zero(t, handler.confirmations)
	require.NotContains(t, out.String(), "Combine 2 stacks")
}
