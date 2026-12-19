package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/getstackit/stackit/internal/git"
)

// MergeInventory is a repository-wide snapshot, independent of local refs.
type MergeInventory struct {
	Viewer string
	PRs    []OpenPR
}

// OpenPR retains GitHub's base and head identity. A fork can use the same
// branch name as a local stack without being part of it.
type OpenPR struct {
	Number                                           git.PRNumber
	Title, URL, HeadRefName, HeadRefOID, BaseRefName string
	IsDraft, IsCrossRepository                       bool
	Author                                           struct{ Login string }
	Mergeable, MergeStateStatus                      string
	ReviewDecision                                   ReviewDecision
	ReviewThreads                                    struct {
		Nodes    []struct{ IsResolved bool }
		PageInfo struct{ HasNextPage bool }
	}
	Commits connection[struct {
		Commit struct {
			StatusCheckRollup *struct {
				Contexts struct {
					Nodes    []checkNode
					PageInfo struct{ HasNextPage bool }
				}
			}
		}
	}]
}

// CheckSummary includes the lock check and ignores stack order only on
// dependent PRs. Truncated check sets cannot establish readiness.
type CheckSummary struct {
	Failed, Running []string
	Unknown         bool
}

func (p OpenPR) Checks(dependent bool) CheckSummary {
	var result CheckSummary
	if len(p.Commits.Nodes) != 1 {
		result.Unknown = true
		return result
	}
	rollup := p.Commits.Nodes[0].Commit.StatusCheckRollup
	if rollup == nil {
		return result // no checks configured
	}
	result.Unknown = rollup.Contexts.PageInfo.HasNextPage
	latest := make(map[string]*CheckDetail)
	for _, node := range rollup.Contexts.Nodes {
		d := node.detail()
		if d == nil {
			result.Unknown = true
			continue
		}
		if dependent && d.Name == stackitStackOrderCheckName {
			continue
		}
		if old := latest[d.Name]; old == nil || d.StartedAt.After(old.StartedAt) {
			latest[d.Name] = d
		}
	}
	for _, d := range latest {
		switch {
		case d.Status != CheckRunStatusCompleted:
			result.Running = append(result.Running, d.Name)
		case d.Conclusion == CheckConclusionSuccess || d.Conclusion == CheckConclusionNeutral || d.Conclusion == CheckConclusionSkipped:
		case d.Conclusion == "":
			result.Unknown = true
		default:
			result.Failed = append(result.Failed, d.Name)
		}
	}
	slices.Sort(result.Failed)
	slices.Sort(result.Running)
	return result
}

const mergeInventoryQuery = `query MergeInventory($owner:String!, $repo:String!, $cursor:String) {
  viewer { login }
  repository(owner:$owner, name:$repo) {
    pullRequests(first:25, after:$cursor, states:OPEN, orderBy:{field:CREATED_AT,direction:ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number title url headRefName headRefOid baseRefName isCrossRepository
        isDraft author { login } mergeable mergeStateStatus reviewDecision
        reviewThreads(first:100) { pageInfo { hasNextPage } nodes { isResolved } }
        commits(last:1) { nodes { commit { statusCheckRollup {
          contexts(first:100) {
            pageInfo { hasNextPage }
            nodes {
              __typename
              ... on CheckRun { name status conclusion startedAt completedAt }
              ... on StatusContext { context state createdAt }
            }
          }
        } } } }
      }
    }
  }
}`

// ReadMergeInventory fails the whole read on a missing page. A partial list
// could make a dependent PR appear to be an independent root.
func ReadMergeInventory(ctx context.Context, runner GitCommandRunner) (MergeInventory, error) {
	repo, err := getRemoteRepository(ctx, runner)
	if err != nil {
		return MergeInventory{}, err
	}
	return readInventoryPages(func(cursor string) ([]byte, error) {
		vars := map[string]any{"owner": repo.Owner, "repo": repo.Name}
		if cursor != "" {
			vars["cursor"] = cursor
		}
		return executeGraphQLQuery(ctx, runner, mergeInventoryQuery, vars)
	})
}

func readInventoryPages(fetch func(string) ([]byte, error)) (MergeInventory, error) {
	var result MergeInventory
	seen := map[string]bool{}
	cursor := ""
	for {
		body, err := fetch(cursor)
		if err != nil {
			return MergeInventory{}, fmt.Errorf("list open pull requests: %w", err)
		}
		var page struct {
			Data struct {
				Viewer     struct{ Login string }
				Repository struct {
					PullRequests struct {
						PageInfo struct {
							HasNextPage bool
							EndCursor   string
						}
						Nodes []OpenPR
					}
				}
			}
			Errors []json.RawMessage
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return MergeInventory{}, err
		}
		prs := page.Data.Repository.PullRequests
		if len(page.Errors) > 0 || prs.Nodes == nil || page.Data.Viewer.Login == "" {
			return MergeInventory{}, errors.New("incomplete GitHub pull request response")
		}
		result.Viewer = page.Data.Viewer.Login
		result.PRs = append(result.PRs, prs.Nodes...)
		if !prs.PageInfo.HasNextPage {
			return result, nil
		}
		cursor = prs.PageInfo.EndCursor
		if cursor == "" || seen[cursor] {
			return MergeInventory{}, errors.New("invalid pull request page cursor")
		}
		seen[cursor] = true
	}
}
