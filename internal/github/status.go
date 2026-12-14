// Package github provides a client for interacting with the GitHub API.
package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/getstackit/stackit/internal/git"
)

// Status check constants
const (
	// Commit-status (StatusContext) states, distinct from check-run conclusions.
	checkStateFailure = "FAILURE"
	checkStateError   = "ERROR"
	checkStatePending = "PENDING"
	checkTypeCheckRun = "CheckRun"

	// Stackit check names - these checks are excluded from CI status evaluation
	// because they are part of stackit's own workflow and expected to fail
	// during merge operations.
	stackitLockCheckName       = "Check Lock Status"
	stackitStackOrderCheckName = "Check Stack Order"
)

// ReviewDecision is a GitHub PR review decision.
type ReviewDecision string

const (
	ReviewDecisionApproved         ReviewDecision = "APPROVED"
	ReviewDecisionChangesRequested ReviewDecision = "CHANGES_REQUESTED"
	ReviewDecisionReviewRequired   ReviewDecision = "REVIEW_REQUIRED"
)

// ChecksByBranch maps branch names to their PR check status. Branches without
// a PR (or whose status could not be fetched) are absent.
type ChecksByBranch map[string]*CheckStatus

// Get returns the check status for a branch, or nil if unknown.
// Safe to call on a nil map.
func (c ChecksByBranch) Get(branch string) *CheckStatus {
	return c[branch]
}

// IsApproved returns true if the review decision indicates approval
func (s *CheckStatus) IsApproved() bool {
	return s.ReviewDecision == ReviewDecisionApproved
}

// HasFailingChecks returns true if any CI checks are failing
func (s *CheckStatus) HasFailingChecks() bool {
	return !s.Passing
}

// HasPendingChecks returns true if any CI checks are pending
func (s *CheckStatus) HasPendingChecks() bool {
	return s.Pending
}

// IsReady returns true if all checks pass and the PR is approved
func (s *CheckStatus) IsReady() bool {
	return s.Passing && !s.Pending && s.IsApproved()
}

// BatchGetPRChecksStatusGraphQL returns the check status for multiple branches using a single GraphQL query.
// This function fetches both CI check status and PR review decisions in a single request for efficiency.
func BatchGetPRChecksStatusGraphQL(ctx context.Context, runner GitCommandRunner, repo Repo, branchNames []string) (ChecksByBranch, error) {
	if len(branchNames) == 0 {
		return make(ChecksByBranch), nil
	}

	query, variables := buildPRStatusQuery(repo, branchNames)

	body, err := executeGraphQLQuery(ctx, runner, query, variables)
	if err != nil {
		return nil, err
	}

	return parsePRStatusResponse(body, branchNames)
}

// buildPRStatusQuery builds a GraphQL query that fetches PR status for each
// branch under a b<index> alias. Branch names are passed as variables, never
// spliced into the query text: a double quote is legal in a Git ref name and
// would otherwise end the string literal and produce a malformed query.
func buildPRStatusQuery(repo Repo, branches []string) (string, map[string]any) {
	var queryBuilder strings.Builder
	queryBuilder.WriteString("query($owner: String!, $repo: String!")
	for i := range branches {
		fmt.Fprintf(&queryBuilder, ", $b%d: String!", i)
	}
	queryBuilder.WriteString(") {\n")
	queryBuilder.WriteString("  repository(owner: $owner, name: $repo) {\n")
	for i := range branches {
		fmt.Fprintf(&queryBuilder, "    b%d: pullRequests(headRefName: $b%d, first: 1, orderBy: {field: CREATED_AT, direction: DESC}) {\n", i, i)
		queryBuilder.WriteString("      nodes {\n")
		queryBuilder.WriteString("        state\n")
		queryBuilder.WriteString("        author { login }\n")
		queryBuilder.WriteString("        reviewDecision\n")
		queryBuilder.WriteString("        commits(last: 1) {\n")
		queryBuilder.WriteString("          nodes {\n")
		queryBuilder.WriteString("            commit {\n")
		queryBuilder.WriteString("              oid\n")
		queryBuilder.WriteString("              statusCheckRollup {\n")
		queryBuilder.WriteString("                state\n")
		queryBuilder.WriteString("                contexts(first: 100) {\n")
		queryBuilder.WriteString("                  nodes {\n")
		queryBuilder.WriteString("                    __typename\n")
		queryBuilder.WriteString("                    ... on CheckRun {\n")
		queryBuilder.WriteString("                      name\n")
		queryBuilder.WriteString("                      status\n")
		queryBuilder.WriteString("                      conclusion\n")
		queryBuilder.WriteString("                      startedAt\n")
		queryBuilder.WriteString("                      completedAt\n")
		queryBuilder.WriteString("                    }\n")
		queryBuilder.WriteString("                    ... on StatusContext {\n")
		queryBuilder.WriteString("                      context\n")
		queryBuilder.WriteString("                      state\n")
		queryBuilder.WriteString("                      createdAt\n")
		queryBuilder.WriteString("                    }\n")
		queryBuilder.WriteString("                  }\n")
		queryBuilder.WriteString("                }\n")
		queryBuilder.WriteString("              }\n")
		queryBuilder.WriteString("            }\n")
		queryBuilder.WriteString("          }\n")
		queryBuilder.WriteString("        }\n")
		queryBuilder.WriteString("      }\n")
		queryBuilder.WriteString("    }\n")
	}
	queryBuilder.WriteString("  }\n")
	queryBuilder.WriteString("}\n")

	variables := map[string]any{
		graphqlVarOwner: repo.Owner,
		graphqlVarRepo:  repo.Name,
	}
	for i, name := range branches {
		variables[fmt.Sprintf("b%d", i)] = name
	}
	return queryBuilder.String(), variables
}

// parsePRStatusResponse parses the GraphQL response for PR status queries
func parsePRStatusResponse(body []byte, branches []string) (ChecksByBranch, error) {
	repo, err := parseRepository(body)
	if err != nil {
		return nil, err
	}
	results := make(ChecksByBranch, len(branches))
	for i, branch := range branches {
		prs := decodeAlias[connection[*statusPR]](repo, fmt.Sprintf("b%d", i))
		if prs != nil && len(prs.Nodes) > 0 && prs.Nodes[0] != nil {
			results[branch] = prs.Nodes[0].status()
		}
	}
	return results, nil
}

type statusPR struct {
	State          git.PRState
	Author         struct{ Login string }
	ReviewDecision ReviewDecision
	Commits        connection[struct {
		Commit struct{ StatusCheckRollup *checkRollup }
	}]
}

type checkRollup struct{ Contexts connection[checkNode] }

type checkNode struct {
	TypeName                                         string `json:"__typename"`
	Name, Status, Conclusion, StartedAt, CompletedAt string
	Context, State, CreatedAt                        string
}

func (pr *statusPR) status() *CheckStatus {
	status := &CheckStatus{Passing: true, State: pr.State, Author: pr.Author.Login, ReviewDecision: pr.ReviewDecision}
	if len(pr.Commits.Nodes) > 0 {
		if rollup := pr.Commits.Nodes[0].Commit.StatusCheckRollup; rollup != nil {
			rollup.apply(status)
		}
	}
	return status
}

func (r *checkRollup) apply(status *CheckStatus) {
	// A rerun supersedes an earlier result with the same check name.
	checksByName := make(map[string]*CheckDetail)
	for _, node := range r.Contexts.Nodes {
		detail := node.detail()
		// Stackit's own checks are expected to fail during merge operations.
		if detail == nil || detail.Name == stackitLockCheckName || detail.Name == stackitStackOrderCheckName {
			continue
		}
		if existing := checksByName[detail.Name]; existing == nil || detail.FinishedAt.After(existing.FinishedAt) {
			checksByName[detail.Name] = detail
		}
	}

	// Second pass: evaluate status based on deduplicated checks
	hasPending := false
	hasFailing := false
	checks := make([]CheckDetail, 0, len(checksByName))

	for _, detail := range checksByName {
		if detail.Status == CheckRunStatusQueued || detail.Status == CheckRunStatusInProgress {
			hasPending = true
		}
		if detail.Conclusion == CheckConclusionFailure || detail.Conclusion == CheckConclusionCanceled || detail.Conclusion == CheckConclusionTimedOut || detail.Conclusion == CheckConclusionActionRequired {
			hasFailing = true
		}
		checks = append(checks, *detail)
	}
	// checksByName is a map, so sort to keep the order stable across calls
	// (it reaches the API and web UI).
	slices.SortFunc(checks, func(a, b CheckDetail) int { return strings.Compare(a.Name, b.Name) })

	status.Passing = !hasFailing
	status.Pending = hasPending
	status.Checks = checks
}

func (n checkNode) detail() *CheckDetail {
	detail := &CheckDetail{}
	switch n.TypeName {
	case checkTypeCheckRun:
		detail.Name = n.Name
		detail.Status = CheckRunStatus(strings.ToUpper(n.Status))
		detail.Conclusion = CheckConclusion(strings.ToUpper(n.Conclusion))
		detail.StartedAt, _ = time.Parse(time.RFC3339, n.StartedAt)
		detail.FinishedAt, _ = time.Parse(time.RFC3339, n.CompletedAt)
	case "StatusContext":
		detail.Name = n.Context
		detail.Status = CheckRunStatusCompleted
		switch strings.ToUpper(n.State) {
		case checkStatePending:
			detail.Status = CheckRunStatusInProgress
		case checkStateFailure, checkStateError:
			detail.Conclusion = CheckConclusionFailure
		case string(CheckConclusionSuccess):
			detail.Conclusion = CheckConclusionSuccess
		}
		detail.StartedAt, _ = time.Parse(time.RFC3339, n.CreatedAt)
		detail.FinishedAt = detail.StartedAt
	default:
		return nil
	}
	return detail
}
