package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func TestCreateStack(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/acme/widget/stacks", r.URL.Path)

		var body createStackRequest
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, []git.PRNumber{12, 34}, body.PullRequests)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id": 99, "number": 7, "url": "https://api.github.com/repos/acme/widget/stacks/7", "base": {"ref": "main"}, "pull_requests": [{"number": 12}, {"number": 34}]}`))
	}))
	defer server.Close()

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithTransport(server.Client().Transport), github.WithURLs(&baseURL, &baseURL))
	require.NoError(t, err)
	stackClient := &StackitGitHubClient{client: client, repo: Repo{Owner: "acme", Name: "widget"}}

	stack, err := stackClient.CreateStack(t.Context(), []git.PRNumber{12, 34})
	require.NoError(t, err)
	require.Equal(t, StackNumber(7), stack.Number)
	require.Equal(t, "main", stack.Base.Ref)
	require.Len(t, stack.PullRequests, 2)
}

func TestCreateStackRequiresTwoPullRequests(t *testing.T) {
	t.Parallel()

	stackClient := &StackitGitHubClient{}
	_, err := stackClient.CreateStack(t.Context(), []git.PRNumber{12})
	require.EqualError(t, err, "a GitHub Stack requires at least two pull requests")
}

func TestCreateStackRejectsMoreThanOneHundredPullRequests(t *testing.T) {
	t.Parallel()

	stackClient := &StackitGitHubClient{}
	_, err := stackClient.CreateStack(t.Context(), make([]git.PRNumber, MaxStackPullRequests+1))
	require.EqualError(t, err, "a GitHub Stack supports at most 100 pull requests (got 101)")
}

func TestEnsureStackExtendsExistingStack(t *testing.T) {
	t.Parallel()

	var addRequests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widget/stacks":
			assert.Equal(t, "12", r.URL.Query().Get("pull_request"))
			_, _ = w.Write([]byte(`[{"number": 7, "pull_requests": [{"number": 12}, {"number": 34}]}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widget/stacks/7/add":
			addRequests++
			var body createStackRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, []git.PRNumber{56}, body.PullRequests)
			_, _ = w.Write([]byte(`{"number": 7, "pull_requests": [{"number": 12}, {"number": 34}, {"number": 56}]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithTransport(server.Client().Transport), github.WithURLs(&baseURL, &baseURL))
	require.NoError(t, err)
	stackClient := &StackitGitHubClient{client: client, repo: Repo{Owner: "acme", Name: "widget"}}

	stack, action, err := EnsureStack(t.Context(), stackClient, []git.PRNumber{12, 34, 56})
	require.NoError(t, err)
	require.Equal(t, StackSyncExtended, action)
	require.Equal(t, StackNumber(7), stack.Number)
	require.Equal(t, 1, addRequests)
}

func TestEnsureStackSkipsMatchingExistingStack(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/repos/acme/widget/stacks", r.URL.Path)
		_, _ = w.Write([]byte(`[{"number": 7, "pull_requests": [{"number": 12}, {"number": 34}]}]`))
	}))
	defer server.Close()

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithTransport(server.Client().Transport), github.WithURLs(&baseURL, &baseURL))
	require.NoError(t, err)
	stackClient := &StackitGitHubClient{client: client, repo: Repo{Owner: "acme", Name: "widget"}}

	stack, action, err := EnsureStack(t.Context(), stackClient, []git.PRNumber{12, 34})
	require.NoError(t, err)
	require.Equal(t, StackSyncUnchanged, action)
	require.Equal(t, StackNumber(7), stack.Number)
}

// TestEnsureStackRebuildsDivergedStack covers the state a fold or a
// close-and-resubmit leaves behind: the stack still lists PRs that are no
// longer the chain being submitted. GitHub has no endpoint to remove one PR,
// so the only repair is unstack + create.
func TestEnsureStackRebuildsDivergedStack(t *testing.T) {
	t.Parallel()

	var unstacked, created int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widget/stacks":
			_, _ = w.Write([]byte(`[{"number": 7, "pull_requests": [{"number": 12}, {"number": 34}, {"number": 56}]}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widget/stacks/7/unstack":
			unstacked++
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widget/stacks":
			created++
			var body createStackRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, []git.PRNumber{12, 78, 90}, body.PullRequests)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"number": 8, "pull_requests": [{"number": 12}, {"number": 78}, {"number": 90}]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithTransport(server.Client().Transport), github.WithURLs(&baseURL, &baseURL))
	require.NoError(t, err)
	stackClient := &StackitGitHubClient{client: client, repo: Repo{Owner: "acme", Name: "widget"}}

	stack, action, err := EnsureStack(t.Context(), stackClient, []git.PRNumber{12, 78, 90})
	require.NoError(t, err)
	require.Equal(t, StackSyncRebuilt, action)
	require.Equal(t, StackNumber(8), stack.Number)
	require.Equal(t, 1, unstacked)
	require.Equal(t, 1, created)
}

// TestEnsureStackRefusesRebuildWhenMergedPRsRemain covers the case GitHub
// pins in place: merged/queued PRs cannot leave a stack, so unstack returns
// 200 with them still listed and no rebuild is possible. Creating anyway would
// fail, so the error has to explain why.
func TestEnsureStackRefusesRebuildWhenMergedPRsRemain(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widget/stacks":
			_, _ = w.Write([]byte(`[{"number": 7, "pull_requests": [{"number": 12}, {"number": 34}]}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widget/stacks/7/unstack":
			_, _ = w.Write([]byte(`{"number": 7, "pull_requests": [{"number": 12}]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithTransport(server.Client().Transport), github.WithURLs(&baseURL, &baseURL))
	require.NoError(t, err)
	stackClient := &StackitGitHubClient{client: client, repo: Repo{Owner: "acme", Name: "widget"}}

	_, _, err = EnsureStack(t.Context(), stackClient, []git.PRNumber{12, 78})
	require.ErrorContains(t, err, "merged or queued to merge and cannot be unstacked")
}

func TestIsStackBaseConflict(t *testing.T) {
	t.Parallel()

	stackConflict := &github.ErrorResponse{
		Response: &http.Response{StatusCode: http.StatusUnprocessableEntity},
		Errors: []github.Error{{
			Resource: "PullRequest",
			Field:    "base",
			Code:     "invalid",
			Message:  "Cannot change the base branch because the pull request is part of a stack.",
		}},
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil},
		{name: "plain error", err: errors.New("boom")},
		{name: "stack conflict", err: stackConflict, want: true},
		{name: "wrapped stack conflict", err: fmt.Errorf("failed to update pull request: %w", stackConflict), want: true},
		{
			name: "other 422",
			err: &github.ErrorResponse{
				Response: &http.Response{StatusCode: http.StatusUnprocessableEntity},
				Errors:   []github.Error{{Field: "base", Code: "invalid", Message: "No commits between main and feature"}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, IsStackBaseConflict(tt.err))
		})
	}
}

// stackAPIStub serves the Stacks API endpoints EnsureStack uses. existing is
// the stack GitHub reports for any PR; unstackRemaining is what unstack leaves
// pinned (nil answers 204). It records created and added PR lists.
type stackAPIStub struct {
	existing         string
	unstackRemaining string
	unstacked        int
	created          [][]git.PRNumber
	added            [][]git.PRNumber
}

func (s *stackAPIStub) client(t *testing.T) *StackitGitHubClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widget/stacks":
			_, _ = w.Write([]byte(s.existing))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widget/stacks/7/unstack":
			s.unstacked++
			if s.unstackRemaining == "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_, _ = w.Write([]byte(s.unstackRemaining))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widget/stacks/7/add":
			var body createStackRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			s.added = append(s.added, body.PullRequests)
			_, _ = w.Write([]byte(`{"number": 7}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widget/stacks":
			var body createStackRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			s.created = append(s.created, body.PullRequests)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"number": 8}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithTransport(server.Client().Transport), github.WithURLs(&baseURL, &baseURL))
	require.NoError(t, err)
	return &StackitGitHubClient{client: client, repo: Repo{Owner: "acme", Name: "widget"}}
}

// After the bottom PR of a native Stack merges, GitHub keeps it listed in the
// stack and the next submit's chain starts one PR higher. That is the stack
// working as intended, not divergence: it must not be unstacked.
func TestEnsureStackIgnoresMergedBottom(t *testing.T) {
	t.Parallel()

	const mergedBottom = `[{"number": 7, "pull_requests": [
		{"number": 12, "merged_at": "2026-12-09T12:31:04Z"}, {"number": 34}, {"number": 56}]}]`

	tests := []struct {
		name       string
		submitted  []git.PRNumber
		wantAction StackSyncAction
		wantAdded  [][]git.PRNumber
	}{
		{name: "remaining chain is unchanged", submitted: []git.PRNumber{34, 56}, wantAction: StackSyncUnchanged},
		{name: "remaining chain is extended at the top", submitted: []git.PRNumber{34, 56, 78}, wantAction: StackSyncExtended, wantAdded: [][]git.PRNumber{{78}}},
		// submit before sync: the chain still lists the landed bottom PR.
		{name: "chain still including merged bottom is unchanged", submitted: []git.PRNumber{12, 34, 56}, wantAction: StackSyncUnchanged},
		{name: "chain still including merged bottom is extended at the top", submitted: []git.PRNumber{12, 34, 56, 78}, wantAction: StackSyncExtended, wantAdded: [][]git.PRNumber{{78}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			stub := &stackAPIStub{existing: mergedBottom}

			stack, action, err := EnsureStack(t.Context(), stub.client(t), tt.submitted)
			require.NoError(t, err)
			require.Equal(t, tt.wantAction, action)
			require.Equal(t, StackNumber(7), stack.Number)
			require.Zero(t, stub.unstacked, "a stack whose bottom merged must not be dissolved")
			require.Empty(t, stub.created)
			require.Equal(t, tt.wantAdded, stub.added)
		})
	}
}

// A diverged chain that includes a merged PR can never be rebuilt, because the
// merged PR cannot leave the old stack. The refusal must come before unstack:
// dissolving first would strip the open PRs from their stack and still fail.
func TestEnsureStackRefusesWithoutUnstackingWhenChainIncludesMergedPR(t *testing.T) {
	t.Parallel()

	stub := &stackAPIStub{
		existing: `[{"number": 7, "pull_requests": [
			{"number": 12, "merged_at": "2026-12-09T12:31:04Z"}, {"number": 34}, {"number": 56}]}]`,
	}

	_, _, err := EnsureStack(t.Context(), stub.client(t), []git.PRNumber{12, 56})
	require.ErrorContains(t, err, "PRs [12] have merged and cannot be restacked")
	require.Zero(t, stub.unstacked, "the stack must not be dissolved when the rebuild cannot succeed")
	require.Empty(t, stub.created)
}

// Unstack frees every open PR even when merged ones stay pinned. When none of
// the pinned PRs belongs to the submitted chain, the chain must still get a
// stack — giving up here left the open PRs with no stack at all.
func TestEnsureStackRebuildsAroundPinnedMergedPRs(t *testing.T) {
	t.Parallel()

	stub := &stackAPIStub{
		existing: `[{"number": 7, "pull_requests": [
			{"number": 12, "merged_at": "2026-12-09T12:31:04Z"}, {"number": 34}, {"number": 56}]}]`,
		unstackRemaining: `{"number": 7, "pull_requests": [{"number": 12, "merged_at": "2026-12-09T12:31:04Z"}]}`,
	}

	stack, action, err := EnsureStack(t.Context(), stub.client(t), []git.PRNumber{34, 78})
	require.NoError(t, err)
	require.Equal(t, StackSyncRebuilt, action)
	require.Equal(t, StackNumber(8), stack.Number)
	require.Equal(t, 1, stub.unstacked)
	require.Equal(t, [][]git.PRNumber{{34, 78}}, stub.created)
}

// A stack whose every PR has merged has no open chain to compare against or
// extend. A new chain that is found through it is rebuilt into a fresh stack
// rather than appended to the finished one.
func TestEnsureStackRebuildsFullyMergedStack(t *testing.T) {
	t.Parallel()

	stub := &stackAPIStub{
		existing:         `[{"number": 7, "pull_requests": [{"number": 12, "merged_at": "2026-12-09T12:31:04Z"}]}]`,
		unstackRemaining: `{"number": 7, "pull_requests": [{"number": 12, "merged_at": "2026-12-09T12:31:04Z"}]}`,
	}

	_, action, err := EnsureStack(t.Context(), stub.client(t), []git.PRNumber{34, 56})
	require.NoError(t, err)
	require.Equal(t, StackSyncRebuilt, action)
	require.Empty(t, stub.added, "a fully merged stack must not be extended")
	require.Equal(t, [][]git.PRNumber{{34, 56}}, stub.created)
}
