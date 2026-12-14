package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/xslices"

	"github.com/getstackit/stackit/internal/git"
)

func fetchPRsByNumber[T any](ctx context.Context, runner GitCommandRunner, repo Repo, numbers []git.PRNumber, fields string, parse func([]byte, []git.PRNumber) (map[git.PRNumber]T, error)) (map[git.PRNumber]T, error) {
	if len(numbers) == 0 {
		return make(map[git.PRNumber]T), nil
	}
	unique := xslices.Unique(numbers)
	query := buildPRNumberQuery(unique, fields)
	variables := map[string]any{graphqlVarOwner: repo.Owner, graphqlVarRepo: repo.Name}
	body, err := executeGraphQLQuery(ctx, runner, query, variables)
	if err != nil {
		return nil, err
	}
	return parse(body, unique)
}

func buildPRNumberQuery(prNumbers []git.PRNumber, fields string) string {
	var b strings.Builder
	b.WriteString("query($owner: String!, $repo: String!) {\n")
	b.WriteString("  repository(owner: $owner, name: $repo) {\n")
	for _, n := range prNumbers {
		fmt.Fprintf(&b, "    pr_%d: pullRequest(number: %d) { %s }\n", n, n, fields)
	}
	b.WriteString("  }\n")
	b.WriteString("}\n")
	return b.String()
}

// Decode aliases separately so a null or malformed result cannot discard its siblings.
type repositoryAliases map[string]json.RawMessage

func parseRepository(body []byte) (repositoryAliases, error) {
	var resp struct {
		Data   struct{ Repository repositoryAliases }
		Errors []struct{ Message string }
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse GraphQL response: %w", err)
	}
	if resp.Data.Repository == nil {
		if len(resp.Errors) > 0 {
			return nil, fmt.Errorf("graphql error: %s", resp.Errors[0].Message)
		}
		return nil, errors.New("invalid GraphQL response format: missing repository")
	}
	return resp.Data.Repository, nil
}

func decodeAlias[T any](repo repositoryAliases, alias string) *T {
	var node *T
	if raw := repo[alias]; len(raw) == 0 || json.Unmarshal(raw, &node) != nil {
		return nil
	}
	return node
}

type connection[T any] struct{ Nodes []T }

func parsePRNumberQueryResponse[T, V any](body []byte, prNumbers []git.PRNumber, decode func(*T) (V, bool)) (map[git.PRNumber]V, error) {
	repo, err := parseRepository(body)
	if err != nil {
		return nil, err
	}
	results := make(map[git.PRNumber]V, len(prNumbers))
	for _, n := range prNumbers {
		node := decodeAlias[T](repo, fmt.Sprintf("pr_%d", n))
		if node == nil {
			continue
		}
		if value, ok := decode(node); ok {
			results[n] = value
		}
	}
	return results, nil
}
