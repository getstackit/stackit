package handlers

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/submit"
)

func TestSubmitResponseKeepsPartialResults(t *testing.T) {
	t.Parallel()
	result := submit.Result{Outcome: submit.OutcomeComplete, Message: "Submit complete"}
	// More branches than the old progress channel could buffer.
	for i := range 100 {
		result.Branches = append(result.Branches, submit.BranchResult{Branch: fmt.Sprintf("branch-%d", i), Status: "done", URL: "https://example.org/pull/1"})
	}
	require.True(t, submitResponseFrom(result).Success)
	result.Outcome = submit.OutcomeFailed
	result.Error = "failed to push"
	result.Branches[0].Warnings = []string{"label unavailable"}
	result.Branches[98] = submit.BranchResult{Branch: "skipped", Status: "skipped", SkipReason: "parent skipped"}
	result.Branches[99] = submit.BranchResult{Branch: "failed", Status: "error", Error: "remote rejected"}
	response := submitResponseFrom(result)
	require.False(t, response.Success)
	require.Equal(t, result.Error, response.Message)
	require.Len(t, response.Branches, 100)
	require.Equal(t, result.Branches[0].URL, response.Branches[0].URL)
	require.Equal(t, result.Branches[0].Warnings, response.Branches[0].Warnings)
	require.Equal(t, "parent skipped", response.Branches[98].SkipReason)
	require.Equal(t, "remote rejected", response.Branches[99].Error)
}
