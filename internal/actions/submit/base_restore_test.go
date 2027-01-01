package submit

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// interruptUpdateClient cancels the submit once the PR targets trunk, and like
// a real client refuses to send anything on a canceled context.
type interruptUpdateClient struct {
	github.Client
	cancel context.CancelFunc
	bases  []string
}

func (c *interruptUpdateClient) UpdatePullRequest(ctx context.Context, _ git.PRNumber, opts github.UpdatePROptions) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.bases = append(c.bases, *opts.Base)
	c.cancel()
	return nil, nil
}

func TestCanceledUpdateRestoresPullRequestBase(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("base", "api")
	staleBase, err := s.Engine.GetBranch("base").Revision(t.Context())
	require.NoError(t, err)
	number := git.PRNumber(42)
	require.NoError(t, s.Engine.UpsertPrInfo(t.Context(), s.Engine.GetBranch("api"), &engine.PrInfo{
		Number: &number, State: "OPEN", Base: "base", BaseSHA: staleBase,
	}))
	s.Checkout("base")
	require.NoError(t, s.Scene.Repo.RunGitCommand("commit", "--amend", "-m", "base: rewritten"))
	s.Rebuild()
	newBase, err := s.Engine.GetBranch("base").Revision(t.Context())
	require.NoError(t, err)
	head, err := s.Engine.GetBranch("api").Revision(t.Context())
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &interruptUpdateClient{cancel: cancel}
	s.Context.GitHubClient = client
	_, err = updatePullRequestQuiet(ctx, DepsFrom(s.Context), Info{
		BranchName: "api", Base: "base", BaseSHA: newBase, HeadSHA: head, PRNumber: &number, Metadata: &PRMetadata{},
	}, Options{}, newSubmission(nil))
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []string{"main", "base"}, client.bases, "a canceled submit must not leave the PR targeting trunk")
}
