package testhelpers

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/getstackit/stackit/internal/workpool"

	"github.com/google/go-github/v94/github"

	"github.com/getstackit/stackit/internal/git"
	githubpkg "github.com/getstackit/stackit/internal/github"
)

// MockGitHubClient implements githubpkg.Client using the mock server
type MockGitHubClient struct {
	client *github.Client
	owner  string
	repo   string
	config *MockGitHubServerConfig
}

// NewMockGitHubClientInterface creates a GitHubClient interface implementation
// using the mock server
func NewMockGitHubClientInterface(client *github.Client, owner, repo string, config *MockGitHubServerConfig) githubpkg.Client {
	return &MockGitHubClient{
		client: client,
		owner:  owner,
		repo:   repo,
		config: config,
	}
}

// Repo returns the repository the client is bound to
func (c *MockGitHubClient) Repo() githubpkg.Repo {
	return githubpkg.Repo{Owner: c.owner, Name: c.repo}
}

// CreateStack records native GitHub Stack creation for submit integration tests.
func (c *MockGitHubClient) CreateStack(_ context.Context, pullRequests []git.PRNumber) (*githubpkg.StackInfo, error) {
	c.config.mu.Lock()
	defer c.config.mu.Unlock()

	if c.config.StackError != nil {
		return nil, c.config.StackError
	}
	created := append([]git.PRNumber(nil), pullRequests...)
	c.config.CreatedStacks = append(c.config.CreatedStacks, created)
	return mockStackInfo(githubpkg.StackNumber(len(c.config.CreatedStacks)), created, c.config.MergedStackPRs), nil
}

// FindStackByPullRequest returns the mock native Stack containing pullRequest.
func (c *MockGitHubClient) FindStackByPullRequest(_ context.Context, pullRequest git.PRNumber) (*githubpkg.StackInfo, error) {
	c.config.mu.Lock()
	defer c.config.mu.Unlock()

	if c.config.StackError != nil {
		return nil, c.config.StackError
	}
	for i, stack := range c.config.CreatedStacks {
		if slices.Contains(stack, pullRequest) {
			return mockStackInfo(githubpkg.StackNumber(i+1), stack, c.config.MergedStackPRs), nil
		}
	}
	return nil, nil
}

// AddPullRequestsToStack extends a mock native Stack in place.
func (c *MockGitHubClient) AddPullRequestsToStack(_ context.Context, stackNumber githubpkg.StackNumber, pullRequests []git.PRNumber) (*githubpkg.StackInfo, error) {
	c.config.mu.Lock()
	defer c.config.mu.Unlock()

	if stackNumber < 1 || int(stackNumber) > len(c.config.CreatedStacks) {
		return nil, fmt.Errorf("GitHub Stack #%d does not exist", stackNumber)
	}
	c.config.CreatedStacks[stackNumber-1] = append(c.config.CreatedStacks[stackNumber-1], pullRequests...)
	return mockStackInfo(stackNumber, c.config.CreatedStacks[stackNumber-1], c.config.MergedStackPRs), nil
}

// UnstackStack empties a mock native Stack, mirroring GitHub dissolving one
// whose pull requests can all be unstacked. MergedStackPRs, if set, models the
// pull requests GitHub refuses to remove.
func (c *MockGitHubClient) UnstackStack(_ context.Context, stackNumber githubpkg.StackNumber) ([]git.PRNumber, error) {
	c.config.mu.Lock()
	defer c.config.mu.Unlock()

	if stackNumber < 1 || int(stackNumber) > len(c.config.CreatedStacks) {
		return nil, fmt.Errorf("GitHub Stack #%d does not exist", stackNumber)
	}

	var pinned []git.PRNumber
	for _, pullRequest := range c.config.CreatedStacks[stackNumber-1] {
		if slices.Contains(c.config.MergedStackPRs, pullRequest) {
			pinned = append(pinned, pullRequest)
		}
	}
	c.config.CreatedStacks[stackNumber-1] = pinned
	return pinned, nil
}

// mockStackInfo builds the Stacks API view of a mock stack. PRs listed in
// merged carry a merge time, as GitHub reports them.
func mockStackInfo(number githubpkg.StackNumber, pullRequests, merged []git.PRNumber) *githubpkg.StackInfo {
	stack := &githubpkg.StackInfo{Number: number, PullRequests: make([]githubpkg.StackPRInfo, len(pullRequests))}
	for i, pullRequest := range pullRequests {
		stack.PullRequests[i].Number = pullRequest
		if slices.Contains(merged, pullRequest) {
			stack.PullRequests[i].MergedAt = new(time.Unix(0, 0).UTC())
		}
	}
	return stack
}

// CreatePullRequest creates a new pull request
func (c *MockGitHubClient) CreatePullRequest(ctx context.Context, opts githubpkg.CreatePROptions) (*githubpkg.PullRequestInfo, error) {
	pr := github.CreatePullRequest{
		Title: new(opts.Title),
		Head:  opts.Head,
		Base:  opts.Base,
		Draft: new(opts.Draft),
	}

	if opts.Body != "" {
		pr.Body = new(opts.Body)
	}

	createdPR, _, err := c.client.PullRequests.Create(ctx, c.owner, c.repo, pr)
	if err != nil {
		return nil, err
	}

	return githubpkg.ToPullRequestInfo(createdPR), nil
}

// UpdatePullRequest updates an existing pull request. A base change is rejected
// while the pull request sits in a native Stack, mirroring GitHub.
func (c *MockGitHubClient) UpdatePullRequest(ctx context.Context, prNumber git.PRNumber, opts githubpkg.UpdatePROptions) ([]string, error) {
	if opts.Base != nil && c.isStacked(prNumber) {
		return nil, fmt.Errorf("failed to update pull request: %w", &github.ErrorResponse{
			Response: &http.Response{StatusCode: http.StatusUnprocessableEntity},
			Message:  "Validation Failed",
			Errors: []github.Error{{
				Resource: "PullRequest",
				Field:    "base",
				Code:     "invalid",
				Message:  "Cannot change the base branch because the pull request is part of a stack.",
			}},
		})
	}

	update := &github.PullRequest{}

	if opts.Title != nil {
		update.Title = opts.Title
	}
	if opts.Body != nil {
		update.Body = opts.Body
	}
	if opts.Base != nil {
		update.Base = &github.PullRequestBranch{
			Ref: opts.Base,
		}
	}

	_, _, err := c.client.PullRequests.Edit(ctx, c.owner, c.repo, int(prNumber), update)
	return nil, err
}

// isStacked reports whether prNumber currently belongs to a mock native Stack.
func (c *MockGitHubClient) isStacked(prNumber git.PRNumber) bool {
	c.config.mu.Lock()
	defer c.config.mu.Unlock()

	return slices.ContainsFunc(c.config.CreatedStacks, func(stack []git.PRNumber) bool {
		return slices.Contains(stack, prNumber)
	})
}

// GetPullRequestByBranch gets a pull request for a branch
func (c *MockGitHubClient) GetPullRequestByBranch(ctx context.Context, branchName string) (*githubpkg.PullRequestInfo, error) {
	pr, err := githubpkg.GetPullRequestByBranch(ctx, c.client, c.Repo(), branchName)
	if err != nil || pr == nil {
		return nil, err
	}
	return githubpkg.ToPullRequestInfo(pr), nil
}

// GetPullRequest gets a pull request by number
func (c *MockGitHubClient) GetPullRequest(ctx context.Context, prNumber git.PRNumber) (*githubpkg.PullRequestInfo, error) {
	pr, _, err := c.client.PullRequests.Get(ctx, c.owner, c.repo, int(prNumber))
	if err != nil {
		return nil, err
	}

	return githubpkg.ToPullRequestInfo(pr), nil
}

// MergePullRequest merges a pull request using the specified merge method
func (c *MockGitHubClient) MergePullRequest(_ context.Context, _ string, _ githubpkg.MergePROptions) error {
	// In tests, just return nil
	return nil
}

// EnableAutoMerge records requested PRs without merging them.
func (c *MockGitHubClient) EnableAutoMerge(ctx context.Context, number git.PRNumber, _ githubpkg.MergeMethod, expectedBase string) error {
	pr, err := c.GetPullRequest(ctx, number)
	if err != nil {
		return err
	}
	if err := pr.CheckAutoMergeBase(expectedBase); err != nil {
		return err
	}
	c.config.mu.Lock()
	defer c.config.mu.Unlock()
	c.config.AutoMergeRequests = append(c.config.AutoMergeRequests, number)
	return c.config.AutoMergeError
}

// GetAllowedMergeMethods returns the allowed merge methods for the repository
func (c *MockGitHubClient) GetAllowedMergeMethods(_ context.Context) (*githubpkg.MergeMethodSettings, error) {
	// In tests, allow all merge methods by default
	return &githubpkg.MergeMethodSettings{
		AllowMergeCommit: true,
		AllowSquashMerge: true,
		AllowRebaseMerge: true,
	}, nil
}

// getPRChecksStatus returns the check status for a PR
func (c *MockGitHubClient) getPRChecksStatus(_ context.Context, _ string) *githubpkg.CheckStatus {
	// In tests, always return passing
	return &githubpkg.CheckStatus{
		Passing: true,
		Pending: false,
		Checks: []githubpkg.CheckDetail{
			{Name: "Mock Check", Status: "COMPLETED", Conclusion: "SUCCESS"},
		},
	}
}

// GetPRChecksStatus returns the check status for a PR
func (c *MockGitHubClient) GetPRChecksStatus(ctx context.Context, branchName string) (*githubpkg.CheckStatus, error) {
	statuses, err := c.BatchGetPRChecksStatus(ctx, []string{branchName})
	if err != nil {
		return nil, err
	}
	return statuses[branchName], nil
}

// BatchGetPRChecksStatus returns the check status for multiple branches
func (c *MockGitHubClient) BatchGetPRChecksStatus(ctx context.Context, branchNames []string) (githubpkg.ChecksByBranch, error) {
	results := make(githubpkg.ChecksByBranch)
	var mu sync.Mutex

	workpool.RunN(branchNames, githubpkg.MaxGitHubConcurrency, func(name string) {
		status := c.getPRChecksStatus(ctx, name)
		mu.Lock()
		results[name] = status
		mu.Unlock()
	})

	return results, nil
}

// BatchGetPRTitles returns synthetic titles for testing
func (c *MockGitHubClient) BatchGetPRTitles(_ context.Context, prNumbers []git.PRNumber) (map[git.PRNumber]string, error) {
	results := make(map[git.PRNumber]string, len(prNumbers))
	for _, num := range prNumbers {
		results[num] = fmt.Sprintf("PR #%d title", num)
	}
	return results, nil
}

// ClosePullRequest closes a pull request
func (c *MockGitHubClient) ClosePullRequest(ctx context.Context, prNumber git.PRNumber) error {
	_, _, err := c.client.PullRequests.Edit(ctx, c.owner, c.repo, int(prNumber), &github.PullRequest{State: new("closed")})
	return err
}

// CreatePRComment creates a new comment on a pull request
func (c *MockGitHubClient) CreatePRComment(ctx context.Context, prNumber git.PRNumber, body string) (int64, error) {
	comment, _, err := c.client.Issues.CreateComment(ctx, c.owner, c.repo, int(prNumber), github.IssueCommentRequest{
		Body: body,
	})
	if err != nil {
		return 0, err
	}
	return comment.GetID(), nil
}

// UpdatePRComment updates an existing pull request comment
func (c *MockGitHubClient) UpdatePRComment(ctx context.Context, commentID int64, body string) error {
	_, _, err := c.client.Issues.UpdateComment(ctx, c.owner, c.repo, commentID, github.IssueCommentRequest{
		Body: body,
	})
	return err
}

// DeletePRComment deletes a pull request comment
func (c *MockGitHubClient) DeletePRComment(ctx context.Context, commentID int64) error {
	_, err := c.client.Issues.DeleteComment(ctx, c.owner, c.repo, commentID)
	return err
}

// ListPRComments lists all comments on a pull request
func (c *MockGitHubClient) ListPRComments(ctx context.Context, prNumber git.PRNumber) ([]githubpkg.PRComment, error) {
	comments, _, err := c.client.Issues.ListComments(ctx, c.owner, c.repo, int(prNumber), &github.IssueListCommentsOptions{
		ListOptions: github.ListOptions{
			PerPage: 100,
		},
	})
	if err != nil {
		return nil, err
	}

	result := make([]githubpkg.PRComment, len(comments))
	for i, comment := range comments {
		result[i] = githubpkg.PRComment{
			ID:   comment.GetID(),
			Body: comment.GetBody(),
		}
	}
	return result, nil
}

// GetCurrentUser returns a mock GitHub username
func (c *MockGitHubClient) GetCurrentUser(_ context.Context) (string, error) {
	return "testuser", nil
}
