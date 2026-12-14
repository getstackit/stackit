package github

import (
	"context"

	"github.com/getstackit/stackit/internal/git"
)

// PRContent is the current title and body of a pull request, fetched in bulk.
type PRContent struct {
	Title string
	Body  string
}

// BatchGetPRContentGraphQL fetches the current title and body for multiple PR
// numbers in a single GraphQL query, replacing one REST GetPullRequest call per
// PR. PRs absent from the response (e.g. not found) are omitted from the map.
func BatchGetPRContentGraphQL(ctx context.Context, runner GitCommandRunner, repo Repo, prNumbers []git.PRNumber) (map[git.PRNumber]PRContent, error) {
	return fetchPRsByNumber(ctx, runner, repo, prNumbers, "title body", parsePRContentResponse)
}

// parsePRContentResponse parses the GraphQL response for PR content queries.
func parsePRContentResponse(body []byte, prNumbers []git.PRNumber) (map[git.PRNumber]PRContent, error) {
	return parsePRNumberQueryResponse(body, prNumbers, func(node *PRContent) (PRContent, bool) { return *node, true })
}
