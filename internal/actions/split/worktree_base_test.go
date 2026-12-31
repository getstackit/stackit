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

type dropBaseHandler struct{ split.InteractiveHandler }

func (dropBaseHandler) Start(string, split.Style)                          {}
func (dropBaseHandler) OnStep(split.Step, handler.StepStatus, string)      {}
func (dropBaseHandler) OnBranchCreated(string)                             {}
func (dropBaseHandler) Cleanup()                                           {}
func (dropBaseHandler) IsInteractive() bool                                { return true }
func (dropBaseHandler) PromptEditCommitMessage() (bool, error)             { return false, nil }
func (dropBaseHandler) PromptSelectHunks(h []git.Hunk) ([]git.Hunk, error) { return h, nil }
func (dropBaseHandler) PromptBranchName(name string, _ []string, _ *engine.BranchSet, _ string) (string, error) {
	return name, nil
}

func TestSplitProtectsWorktreeBase(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.CommitChange("shared", "initial")
	s.CreateBranch("api").CommitChange("shared", "edited").TrackBranch("api", "main")
	s.CreateBranch("anchor").TrackBranch("anchor", "main")
	require.NoError(t, s.Engine.SetBranchType(ctx, s.Engine.GetBranch("anchor"), git.BranchTypeWorktreeAnchor))
	require.NoError(t, s.Engine.SetWorktreeBase(ctx, "anchor", "api"))
	s.CreateBranch("frontend").Commit("frontend").TrackBranch("frontend", "anchor")
	s.Checkout("api").Rebuild()
	before, err := s.Scene.Repo.GetBranchSHA("api")
	require.NoError(t, err)
	err = split.Action(ctx, split.Deps{
		Engine: s.Context.Engine, MutationDeps: actiondeps.Mutation(s.Context), Prompts: s.Context.Prompts(),
	}, split.Options{Style: split.StyleHunk}, dropBaseHandler{})
	require.ErrorContains(t, err, "depend on it")
	s.ExpectBranch("api")
	s.Rebuild()
	testhelpers.ExpectBranches(t, s.Scene.Repo, []string{"main", "api", "anchor", "frontend"})
	after, err := s.Scene.Repo.GetBranchSHA("api")
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Equal(t, "api", s.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical).PRBase("frontend"))
}
