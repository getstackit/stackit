package mergestatus

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/github"
)

func cleanPR(t *testing.T) github.OpenPR {
	t.Helper()
	var p github.OpenPR
	require.NoError(t, json.Unmarshal([]byte(`{"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","commits":{"nodes":[{"commit":{}}]}}`), &p))
	return p
}

func TestReadiness(t *testing.T) {
	t.Parallel()
	p := cleanPR(t)
	require.Equal(t, Ready, assess(p, 0).State)
	require.Equal(t, Waiting, assess(p, 12).State)
	p.MergeStateStatus = "BLOCKED"
	require.Equal(t, Blocked, assess(p, 0).State)
	p.ReviewDecision = github.ReviewDecisionReviewRequired
	require.Equal(t, Review, assess(p, 12).State)
	p.ReviewDecision = github.ReviewDecisionChangesRequested
	require.Equal(t, Blocked, assess(p, 12).State)
	p.IsDraft = true
	require.Equal(t, Draft, assess(p, 0).State)
	p = cleanPR(t)
	p.Mergeable = "UNKNOWN"
	require.Equal(t, Unknown, assess(p, 0).State)
	p.Mergeable = "CONFLICTING"
	require.Equal(t, Blocked, assess(p, 12).State)
	require.Equal(t, Unknown, assess(github.OpenPR{}, 0).State)
}

func TestDependentChecks(t *testing.T) {
	t.Parallel()
	p := cleanPR(t)
	require.NoError(t, json.Unmarshal([]byte(`{"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[
		{"__typename":"CheckRun","name":"Check Stack Order","status":"COMPLETED","conclusion":"FAILURE"},
		{"__typename":"CheckRun","name":"Tests","status":"COMPLETED","conclusion":"FAILURE","startedAt":"2026-01-01T00:00:00Z"},
		{"__typename":"CheckRun","name":"Tests","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-01-02T00:00:00Z"}
	]}}}}]}}`), &p))
	require.Equal(t, Waiting, assess(p, 5).State)
	require.Equal(t, Blocked, assess(p, 0).State)
	checks := &p.Commits.Nodes[0].Commit.StatusCheckRollup.Contexts
	checks.PageInfo.HasNextPage = true
	require.Equal(t, Unknown, assess(p, 5).State)
	checks.Nodes[1].Name = "Check Lock Status"
	checks.Nodes[2].Status = "IN_PROGRESS"
	e := assess(p, 5)
	require.Equal(t, Blocked, e.State)
	require.Equal(t, []string{"Check Lock Status"}, e.Failed)
	require.Equal(t, []string{"Tests"}, e.Pending)
}
