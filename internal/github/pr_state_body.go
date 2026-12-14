package github

import (
	"github.com/getstackit/stackit/internal/git"

	"context"
)

// PRStateBody holds the subset of pull-request fields needed to append a
// consolidation footer and decide whether a PR still needs closing.
type PRStateBody struct {
	State git.PRState
	Body  string
}

// BatchGetPRStateBodyGraphQL fetches the state and body for multiple PR numbers
// in a single GraphQL query, replacing one REST GetPullRequest call per number.
// Numbers with no matching PR are absent from the returned map.
func BatchGetPRStateBodyGraphQL(ctx context.Context, runner GitCommandRunner, repo Repo, prNumbers []git.PRNumber) (map[git.PRNumber]PRStateBody, error) {
	return fetchPRsByNumber(ctx, runner, repo, prNumbers, "state body", parsePRStateBodyResponse)
}

// parsePRStateBodyResponse parses the GraphQL response for PR state/body queries.
func parsePRStateBodyResponse(body []byte, prNumbers []git.PRNumber) (map[git.PRNumber]PRStateBody, error) {
	return parsePRNumberQueryResponse(body, prNumbers, func(node *PRStateBody) (PRStateBody, bool) { return *node, true })
}
