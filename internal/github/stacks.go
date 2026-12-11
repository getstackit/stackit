package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/getstackit/stackit/internal/git"
)

const (
	// MinStackPullRequests is GitHub's minimum number of pull requests in one
	// native Stack.
	MinStackPullRequests = 2
	// MaxStackPullRequests is GitHub's maximum number of pull requests in one
	// native Stack.
	MaxStackPullRequests = 100
)

// StackClient is the narrow GitHub Stacks API surface used by the experimental
// Stackit command. It is deliberately separate from Client while the feature
// is being evaluated, so normal PR operations do not depend on the API.
type StackClient interface {
	CreateStack(ctx context.Context, pullRequests []git.PRNumber) (*StackInfo, error)
	FindStackByPullRequest(ctx context.Context, pullRequest git.PRNumber) (*StackInfo, error)
	AddPullRequestsToStack(ctx context.Context, stackNumber StackNumber, pullRequests []git.PRNumber) (*StackInfo, error)
	UnstackStack(ctx context.Context, stackNumber StackNumber) ([]git.PRNumber, error)
}

// StackNumber is the number GitHub assigns a native Stack. It is distinct from
// git.PRNumber: stacks and pull requests are numbered independently.
type StackNumber int

// StackInfo is GitHub's server-side representation of a linear stack of pull
// requests. PullRequests are ordered from the bottom of the stack to the top.
type StackInfo struct {
	ID           int           `json:"id"`
	Number       StackNumber   `json:"number"`
	URL          string        `json:"url"`
	Base         StackBase     `json:"base"`
	PullRequests []StackPRInfo `json:"pull_requests"`
}

// StackBase is the ultimate base branch shared by the GitHub Stack.
type StackBase struct {
	Ref string `json:"ref"`
}

// StackPRInfo is the minimal pull request representation returned by GitHub's
// Stacks API.
type StackPRInfo struct {
	Number git.PRNumber `json:"number"`
	// MergedAt is set once the pull request has merged. The Stacks API reports
	// a merged PR's state as "closed", so this is the only merged signal.
	MergedAt *time.Time `json:"merged_at"`
	Head     struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
}

// Merged reports whether GitHub has merged this pull request.
func (p StackPRInfo) Merged() bool {
	return p.MergedAt != nil
}

type createStackRequest struct {
	PullRequests []git.PRNumber `json:"pull_requests"`
}

// StackSyncAction describes how EnsureStack reconciled native Stack metadata.
type StackSyncAction string

const (
	StackSyncCreated   StackSyncAction = "created"
	StackSyncExtended  StackSyncAction = "extended"
	StackSyncUnchanged StackSyncAction = "unchanged"
	StackSyncRebuilt   StackSyncAction = "rebuilt"
)

// EnsureStack creates, extends, or leaves unchanged the native GitHub Stack
// containing the supplied bottom-to-top PR chain. Existing stacks may only be
// extended at the top; a chain that diverges from the stack's open PRs is
// rebuilt (see rebuildStack).
func EnsureStack(ctx context.Context, client StackClient, pullRequests []git.PRNumber) (*StackInfo, StackSyncAction, error) {
	if err := ValidateStackPullRequestCount(len(pullRequests)); err != nil {
		return nil, "", err
	}

	existing, err := client.FindStackByPullRequest(ctx, pullRequests[0])
	if err != nil {
		return nil, "", err
	}
	if existing == nil {
		stack, err := client.CreateStack(ctx, pullRequests)
		return stack, StackSyncCreated, err
	}

	existingPRs := stackPullRequestNumbers(existing)
	// A chain that still lists the stack's merged bottom (submit run before
	// sync dropped the landed branch) matches the stack as GitHub records it.
	// Comparing it only against the open PRs would read it as divergence and
	// dissolve the stack.
	if hasPrefix(existingPRs, pullRequests) {
		return existing, StackSyncUnchanged, nil
	}
	if mergedPrefixLen(existing) < len(existingPRs) && hasPrefix(pullRequests, existingPRs) {
		stack, err := client.AddPullRequestsToStack(ctx, existing.Number, pullRequests[len(existingPRs):])
		return stack, StackSyncExtended, err
	}

	// Merged PRs stay at the bottom of a stack forever: GitHub refuses to
	// unstack them. Once the bottom of a stack lands, the submitted chain no
	// longer includes it, so compare against the PRs still open above it.
	// Treating that as divergence would dissolve a perfectly healthy stack
	// after every merge.
	livePRs := existingPRs[mergedPrefixLen(existing):]
	if hasPrefix(livePRs, pullRequests) {
		return existing, StackSyncUnchanged, nil
	}
	if len(livePRs) > 0 && hasPrefix(pullRequests, livePRs) {
		stack, err := client.AddPullRequestsToStack(ctx, existing.Number, pullRequests[len(livePRs):])
		return stack, StackSyncExtended, err
	}

	return rebuildStack(ctx, client, existing, existingPRs, pullRequests)
}

// mergedPrefixLen counts the merged pull requests at the bottom of stack.
func mergedPrefixLen(stack *StackInfo) int {
	for i, pullRequest := range stack.PullRequests {
		if !pullRequest.Merged() {
			return i
		}
	}
	return len(stack.PullRequests)
}

// mergedMembers returns the merged pull requests of stack that appear in chain.
func mergedMembers(stack *StackInfo, chain []git.PRNumber) []git.PRNumber {
	var merged []git.PRNumber
	for _, pullRequest := range stack.PullRequests {
		if pullRequest.Merged() && slices.Contains(chain, pullRequest.Number) {
			merged = append(merged, pullRequest.Number)
		}
	}
	return merged
}

// rebuildStack dissolves a stack whose contents no longer match the submitted
// chain and recreates it from that chain.
//
// GitHub's Stacks API can only append to the top of a stack — there is no
// endpoint that removes an individual pull request. So a stack that diverges
// (typically because a PR in it was closed and resubmitted as a new one, or a
// branch was folded away) has exactly one repair: unstack it and create it
// again. Without this, every later submit reported a mismatch and skipped
// native Stack sync forever, with nothing the user could do from stackit.
//
// Unstack removes only the pull requests GitHub allows to leave a stack;
// merged, merging, and queued ones stay. Queued PRs are not visible in the
// Stacks API, so rather than predict which PRs will be pinned, attempt the
// unstack and let GitHub answer with what remains. The rebuild goes ahead
// unless one of those pinned PRs is part of the submitted chain, since it
// cannot join a new stack while it is held in the old one.
func rebuildStack(ctx context.Context, client StackClient, existing *StackInfo, existingPRs, pullRequests []git.PRNumber) (*StackInfo, StackSyncAction, error) {
	// A merged PR can never leave the stack, so a chain that includes one can
	// never be rebuilt. Refuse before unstacking: dissolving first would strip
	// the open PRs from their stack and still fail.
	if merged := mergedMembers(existing, pullRequests); len(merged) > 0 {
		return nil, "", fmt.Errorf("GitHub Stack #%d has PRs %v, which do not match the submitted chain %v; PRs %v have merged and cannot be restacked (run `stackit sync` to drop landed branches)", existing.Number, existingPRs, pullRequests, merged)
	}

	remaining, err := client.UnstackStack(ctx, existing.Number)
	if err != nil {
		return nil, "", fmt.Errorf("GitHub Stack #%d has PRs %v, which do not match the submitted chain %v, and it could not be dissolved to rebuild: %w", existing.Number, existingPRs, pullRequests, err)
	}
	// Unstack has already freed every PR it could. PRs left behind are merged
	// or queued and stay pinned to the old stack; that only blocks the rebuild
	// when one of them is part of the chain being submitted. Otherwise bailing
	// out here would leave the chain with no stack at all.
	if pinned := slices.DeleteFunc(slices.Clone(remaining), func(n git.PRNumber) bool {
		return !slices.Contains(pullRequests, n)
	}); len(pinned) > 0 {
		return nil, "", fmt.Errorf("GitHub Stack #%d has PRs %v, which do not match the submitted chain %v; PRs %v are merged or queued to merge and cannot be unstacked", existing.Number, existingPRs, pullRequests, pinned)
	}

	stack, err := client.CreateStack(ctx, pullRequests)
	if err != nil {
		return nil, "", fmt.Errorf("dissolved GitHub Stack #%d but could not recreate it from %v: %w", existing.Number, pullRequests, err)
	}
	return stack, StackSyncRebuilt, nil
}

// UnstackStack removes every pull request GitHub permits from a native Stack
// and returns the ones that remain: merged or queued pull requests GitHub
// keeps in place. An empty result means the stack was dissolved outright.
func (c *StackitGitHubClient) UnstackStack(ctx context.Context, stackNumber StackNumber) ([]git.PRNumber, error) {
	path := fmt.Sprintf("repos/%s/%s/stacks/%d/unstack", c.repo.Owner, c.repo.Name, stackNumber)
	req, err := c.client.NewRequest(ctx, http.MethodPost, path, nil)
	if err != nil {
		return nil, fmt.Errorf("build GitHub Stack unstack request: %w", err)
	}

	var remaining StackInfo
	resp, err := c.client.Do(req, &remaining)
	if err != nil {
		return nil, fmt.Errorf("unstack GitHub Stack #%d: %w", stackNumber, err)
	}
	// 204 means the stack is gone; 200 returns whatever is still stacked.
	if resp != nil && resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	return stackPullRequestNumbers(&remaining), nil
}

// IsStackBaseConflict reports whether err is GitHub refusing to retarget a pull
// request because it belongs to a native Stack. Any stackit operation that
// reparents a branch — move, reorder, sync past a merged parent — has to change
// the PR base, and GitHub rejects that outright while the PR sits in a Stack.
// Callers treat this as "the recorded Stack is stale", not as a user error.
func IsStackBaseConflict(err error) bool {
	resp, ok := errors.AsType[*github.ErrorResponse](err)
	if !ok || resp.Response == nil || resp.Response.StatusCode != http.StatusUnprocessableEntity {
		return false
	}
	return slices.ContainsFunc(resp.Errors, func(e github.Error) bool {
		return e.Field == "base" && strings.Contains(e.Message, "part of a stack")
	})
}

// ValidateStackPullRequestCount validates the GitHub Stacks API's request
// bounds before a caller performs any irreversible PR writes.
func ValidateStackPullRequestCount(count int) error {
	if count < MinStackPullRequests {
		return errors.New("a GitHub Stack requires at least two pull requests")
	}
	if count > MaxStackPullRequests {
		return fmt.Errorf("a GitHub Stack supports at most %d pull requests (got %d)", MaxStackPullRequests, count)
	}
	return nil
}

// CreateStack creates a native GitHub Stack from the supplied pull request
// numbers, ordered from bottom to top. GitHub validates that their base refs
// form a contiguous linear chain.
func (c *StackitGitHubClient) CreateStack(ctx context.Context, pullRequests []git.PRNumber) (*StackInfo, error) {
	if err := ValidateStackPullRequestCount(len(pullRequests)); err != nil {
		return nil, err
	}

	path := fmt.Sprintf("repos/%s/%s/stacks", c.repo.Owner, c.repo.Name)
	req, err := c.client.NewRequest(ctx, http.MethodPost, path, createStackRequest{PullRequests: pullRequests})
	if err != nil {
		return nil, fmt.Errorf("build GitHub Stack request: %w", err)
	}

	var stack StackInfo
	if _, err := c.client.Do(req, &stack); err != nil {
		return nil, fmt.Errorf("create GitHub Stack: %w", err)
	}
	return &stack, nil
}

// FindStackByPullRequest returns the native Stack containing pullRequest, if
// it belongs to one.
func (c *StackitGitHubClient) FindStackByPullRequest(ctx context.Context, pullRequest git.PRNumber) (*StackInfo, error) {
	path := fmt.Sprintf("repos/%s/%s/stacks?pull_request=%d", c.repo.Owner, c.repo.Name, pullRequest)
	req, err := c.client.NewRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("build GitHub Stack lookup request: %w", err)
	}

	var stacks []StackInfo
	if _, err := c.client.Do(req, &stacks); err != nil {
		return nil, fmt.Errorf("find GitHub Stack for pull request %d: %w", pullRequest, err)
	}
	if len(stacks) == 0 {
		return nil, nil
	}
	return &stacks[0], nil
}

// AddPullRequestsToStack appends pull requests to the top of an existing
// native Stack. The PRs must be ordered from the current top upward.
func (c *StackitGitHubClient) AddPullRequestsToStack(ctx context.Context, stackNumber StackNumber, pullRequests []git.PRNumber) (*StackInfo, error) {
	if len(pullRequests) == 0 {
		return nil, errors.New("at least one pull request is required to extend a GitHub Stack")
	}

	path := fmt.Sprintf("repos/%s/%s/stacks/%d/add", c.repo.Owner, c.repo.Name, stackNumber)
	req, err := c.client.NewRequest(ctx, http.MethodPost, path, createStackRequest{PullRequests: pullRequests})
	if err != nil {
		return nil, fmt.Errorf("build GitHub Stack extension request: %w", err)
	}

	var stack StackInfo
	if _, err := c.client.Do(req, &stack); err != nil {
		return nil, fmt.Errorf("extend GitHub Stack #%d: %w", stackNumber, err)
	}
	return &stack, nil
}

func stackPullRequestNumbers(stack *StackInfo) []git.PRNumber {
	numbers := make([]git.PRNumber, len(stack.PullRequests))
	for i, pullRequest := range stack.PullRequests {
		numbers[i] = pullRequest.Number
	}
	return numbers
}

func hasPrefix(values, prefix []git.PRNumber) bool {
	return len(values) >= len(prefix) && slices.Equal(values[:len(prefix)], prefix)
}

var _ StackClient = (*StackitGitHubClient)(nil)
