package submit

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func TestSubmissionCollectsPlanAndResults(t *testing.T) {
	t.Parallel()

	pr := git.PRNumber(934)
	h := newSubmission(nil)

	h.OnEvent(BranchPlanEvent{BranchName: "update-me", Action: "update", PRNumber: &pr})
	h.OnEvent(BranchPlanEvent{BranchName: "create-me", Action: "create"})
	h.OnEvent(BranchPlanEvent{BranchName: "skip-me", Skipped: true, SkipReason: "no changes"})
	h.finishBranch("create-me", "https://github.com/getstackit/stackit/pull/935", nil)
	h.finishBranch("update-me", "", errors.New("remote rejected"))
	h.OnEvent(BranchProgressEvent{BranchName: "skip-me", Status: StatusDone})
	h.OnEvent(BranchWarningEvent{BranchName: "create-me", Warning: "failed to add labels"})
	// Footer sync re-emits done without a URL; learned fields must survive.
	h.OnEvent(BranchProgressEvent{BranchName: "create-me", Status: StatusDone})
	h.complete(CompletionEvent{Outcome: OutcomeComplete, Message: "Submit complete"})

	require.Equal(t, OutcomeComplete, h.result.Outcome)
	require.Equal(t, "Submit complete", h.result.Message)
	require.Len(t, h.result.Branches, 3)

	updated := h.result.Branches[0]
	require.Equal(t, "update-me", updated.Branch)
	require.Equal(t, "update", updated.Action)
	require.Equal(t, string(StatusError), updated.Status)
	require.Equal(t, git.PRNumber(934), *updated.PR)
	require.Equal(t, "remote rejected", updated.Error)

	created := h.result.Branches[1]
	require.Equal(t, string(StatusDone), created.Status)
	require.Equal(t, "https://github.com/getstackit/stackit/pull/935", created.URL)
	require.Equal(t, git.PRNumber(935), *created.PR, "PR number derives from the URL when the plan had none")
	require.Equal(t, []string{"failed to add labels"}, created.Warnings)

	skipped := h.result.Branches[2]
	require.Equal(t, string(StatusSkipped), skipped.Status)
	require.Equal(t, "no changes", skipped.SkipReason)
}

func TestSubmitErrorBeforePlanning(t *testing.T) {
	t.Parallel()
	result, err := Run(t.Context(), Deps{}, Options{Publish: true, Draft: true}, nil)
	require.Error(t, err)
	require.Equal(t, err.Error(), result.Error)
	require.Equal(t, OutcomeFailed, result.Outcome)
	require.False(t, result.Success())
	require.Empty(t, result.Branches)
}

func TestSubmissionCollectsEveryGitHubStackEvent(t *testing.T) {
	t.Parallel()

	h := newSubmission(nil)
	h.OnEvent(GitHubStackSyncedEvent{Number: 1, PullRequests: []git.PRNumber{10, 11}, Action: "created"})
	h.OnEvent(GitHubStackSkippedEvent{Reason: "first skipped component"})

	require.NotNil(t, h.result.GitHubStack, "the legacy field remains available for one Stack")
	require.Equal(t, "first skipped component", h.result.GitHubStackSkipped)

	h.OnEvent(GitHubStackSyncedEvent{Number: 2, PullRequests: []git.PRNumber{12, 13}, Action: "extended"})
	h.OnEvent(GitHubStackSkippedEvent{Reason: "second skipped component"})

	require.Equal(t, []GitHubStackResult{
		{Number: 1, PullRequests: []git.PRNumber{10, 11}, Action: "created"},
		{Number: 2, PullRequests: []git.PRNumber{12, 13}, Action: "extended"},
	}, h.result.GitHubStacks)
	require.Equal(t, []string{"first skipped component", "second skipped component"}, h.result.GitHubStackSkips)
	require.Nil(t, h.result.GitHubStack, "the legacy field must not silently discard all but the final Stack")
	require.Empty(t, h.result.GitHubStackSkipped, "the legacy field must not silently discard skipped components")
}
