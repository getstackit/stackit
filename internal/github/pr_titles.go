package github

import (
	"context"

	"github.com/getstackit/stackit/internal/git"
)

// BatchGetPRTitlesGraphQL fetches PR titles for multiple PR numbers using a single GraphQL query.
func BatchGetPRTitlesGraphQL(ctx context.Context, runner GitCommandRunner, repo Repo, prNumbers []git.PRNumber) (map[git.PRNumber]string, error) {
	return fetchPRsByNumber(ctx, runner, repo, prNumbers, "title", parsePRTitlesResponse)
}

// parsePRTitlesResponse parses the GraphQL response for PR title queries.
func parsePRTitlesResponse(body []byte, prNumbers []git.PRNumber) (map[git.PRNumber]string, error) {
	return parsePRNumberQueryResponse(body, prNumbers, func(node *struct{ Title *string }) (string, bool) {
		if node.Title == nil {
			return "", false
		}
		return *node.Title, true
	})
}
