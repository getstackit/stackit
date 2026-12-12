package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
)

// Async merge statuses reported by the merge-async endpoints.
const (
	asyncMergeStatusPending  = "pending"
	asyncMergeStatusMerged   = "merged"
	asyncMergeStatusEnqueued = "enqueued"
	asyncMergeStatusFailed   = "failed"

	// asyncMergeActionDirect matches the synchronous merge endpoint, which
	// never enqueues: a repository that requires a merge queue refuses both.
	asyncMergeActionDirect = "direct_merge"
)

// asyncMergePolling bounds how long a merge-async request is followed before
// giving up. Tests shrink both values.
type asyncMergePolling struct {
	Interval time.Duration
	Timeout  time.Duration
}

var defaultAsyncMergePolling = asyncMergePolling{
	Interval: 2 * time.Second,
	Timeout:  5 * time.Minute,
}

// requiresAsyncMerge reports whether GitHub refused a synchronous merge because
// the pull request belongs to a native GitHub Stack. GitHub answers those with
// a 403 that points at the asynchronous merge endpoint.
func requiresAsyncMerge(err error) bool {
	errResp, ok := errors.AsType[*github.ErrorResponse](err)
	if !ok || errResp.Response == nil {
		return false
	}
	return errResp.Response.StatusCode == http.StatusForbidden &&
		strings.Contains(strings.ToLower(errResp.Message), "asynchronous merge")
}

// mergePullRequestAsync merges a pull request through the merge-async endpoint
// and follows the request until GitHub reports a final state, so callers keep
// the synchronous contract: a nil error means the pull request merged.
//
// headSHA pins the merge to the head the caller saw; GitHub cancels the merge
// if the branch moves before it runs.
func mergePullRequestAsync(ctx context.Context, client *github.Client, repo Repo, number int, headSHA string, opts MergePROptions, polling asyncMergePolling) error {
	method := string(opts.Method)
	action := asyncMergeActionDirect
	req := github.PullRequestMergeAsyncRequest{
		MergeMethod: &method,
		MergeAction: &action,
	}
	if headSHA != "" {
		req.SHA = &headSHA
	}
	if opts.CommitBody != "" {
		req.CommitMessage = &opts.CommitBody
	}

	result, err := asyncMergeResult(client.PullRequests.MergeAsync(ctx, repo.Owner, repo.Name, number, req))
	if err != nil {
		return fmt.Errorf("failed to request asynchronous merge: %w", err)
	}

	// The deadline is a timer rather than a context timeout so an expiry
	// mid-request reads as "still pending", not as a failed poll.
	deadline := time.NewTimer(polling.Timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(polling.Interval)
	defer ticker.Stop()

	for {
		switch result.GetStatus() {
		case asyncMergeStatusMerged:
			return nil
		case asyncMergeStatusEnqueued:
			// A direct merge should never enqueue. If GitHub does, the PR has
			// not landed yet, and reporting success would let callers pull
			// trunk, restack, and clean up as if it had.
			return errors.New("asynchronous merge was added to the merge queue instead of merging; wait for it to land, then run `stackit sync`")
		case asyncMergeStatusFailed:
			return fmt.Errorf("asynchronous merge failed: %s", asyncMergeMessage(result))
		case asyncMergeStatusPending:
		default:
			return fmt.Errorf("asynchronous merge returned unexpected status %q", result.GetStatus())
		}

		uuid := result.GetDetails().GetUUID()
		if uuid == "" {
			return errors.New("asynchronous merge is pending but GitHub returned no request id to follow")
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("stopped waiting for asynchronous merge (request %s): %w", uuid, ctx.Err())
		case <-deadline.C:
			return fmt.Errorf("asynchronous merge still pending after %s (request %s); check the pull request on GitHub",
				polling.Timeout, uuid)
		case <-ticker.C:
		}

		result, err = asyncMergeResult(client.PullRequests.GetMergeAsyncResult(ctx, repo.Owner, repo.Name, number, uuid))
		if err != nil {
			return fmt.Errorf("failed to read asynchronous merge result: %w", err)
		}
	}
}

// asyncMergeResult normalizes a merge-async response. go-github reports a 202
// Accepted as an *AcceptedError carrying the raw body, but for these endpoints
// 202 is the normal "running in the background" answer, so its body is the
// result.
func asyncMergeResult(result *github.PullRequestMergeAsyncResult, _ *github.Response, err error) (*github.PullRequestMergeAsyncResult, error) {
	if accepted, ok := errors.AsType[*github.AcceptedError](err); ok {
		var parsed github.PullRequestMergeAsyncResult
		if jsonErr := json.Unmarshal(accepted.Raw, &parsed); jsonErr != nil {
			return nil, fmt.Errorf("failed to parse accepted merge response: %w", jsonErr)
		}
		return &parsed, nil
	}
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("empty asynchronous merge response")
	}
	return result, nil
}

func asyncMergeMessage(result *github.PullRequestMergeAsyncResult) string {
	if msg := result.GetDetails().GetMessage(); msg != "" {
		return msg
	}
	return "no reason given"
}
