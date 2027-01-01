package github

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/require"
)

func TestIsMergeStateStatusUnsupported(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "GitHub Enterprise field-missing error",
			err:  errors.New("GraphQL error: Field 'mergeStateStatus' doesn't exist on type 'PullRequest'"),
			want: true,
		},
		{
			name: "wrapped error mentioning the field",
			err:  errors.New("failed to get PR mergeable state: GraphQL error: field mergeStateStatus doesn't exist"),
			want: true,
		},
		{
			name: "unrelated GraphQL error",
			err:  errors.New("GraphQL error: Could not resolve to a node with the global id"),
			want: false,
		},
		{
			name: "network error",
			err:  errors.New("failed to execute GraphQL request: connection refused"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, isMergeStateStatusUnsupported(tt.err))
		})
	}
}

func TestMergeableToMergeStateText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		mergeable string
		want      string
	}{
		{
			name:      "MERGEABLE maps to CLEAN",
			mergeable: "MERGEABLE",
			want:      "CLEAN",
		},
		{
			name:      "CONFLICTING maps to DIRTY",
			mergeable: "CONFLICTING",
			want:      "DIRTY",
		},
		{
			name:      "UNKNOWN maps to UNKNOWN",
			mergeable: "UNKNOWN",
			want:      "UNKNOWN",
		},
		{
			name:      "empty maps to UNKNOWN",
			mergeable: "",
			want:      "UNKNOWN",
		},
		{
			name:      "unexpected value maps to UNKNOWN",
			mergeable: "SOMETHING_ELSE",
			want:      "UNKNOWN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, mergeableToMergeStateText(tt.mergeable))
		})
	}
}

// GitHub reports enablePullRequestAutoMerge failures only as GraphQL error
// text, so the literal messages are pinned here: a wording change on GitHub's
// side must fail a test rather than silently send drain down the wrong path.
func TestClassifyEnableAutoMergeError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		err          error
		wantSentinel error
		wantContains string
	}{
		{
			name:         "stacked pull request",
			err:          errors.New("GraphQL error: Auto-merge is not supported for stacked pull requests."),
			wantSentinel: ErrAutoMergeUnsupportedForStack,
			wantContains: "Auto-merge is not supported for stacked pull requests",
		},
		{
			name:         "auto-merge disabled on the repository",
			err:          errors.New("GraphQL error: Pull request auto-merge is not enabled for this repository"),
			wantSentinel: ErrAutoMergeNotEnabled,
		},
		{
			name:         "auto-merge not allowed",
			err:          errors.New("GraphQL error: auto-merge is not allowed"),
			wantSentinel: ErrAutoMergeNotEnabled,
		},
		{
			name:         "unstable status",
			err:          errors.New("GraphQL error: Pull request Pull request is in unstable status"),
			wantSentinel: ErrPRUnstableStatus,
		},
		{
			name:         "already clean",
			err:          errors.New("GraphQL error: Pull request is in clean status"),
			wantSentinel: ErrPRCleanStatus,
		},
		{
			name:         "merge conflicts",
			err:          errors.New("GraphQL error: Pull request is not in a mergeable state"),
			wantContains: "merge conflicts",
		},
		{
			name:         "anything else passes through",
			err:          errors.New("GraphQL error: something new"),
			wantContains: "failed to enable auto-merge: GraphQL error: something new",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := classifyEnableAutoMergeError(tt.err)
			require.Error(t, got)
			if tt.wantSentinel != nil {
				require.ErrorIs(t, got, tt.wantSentinel)
			}
			if tt.wantContains != "" {
				require.ErrorContains(t, got, tt.wantContains)
			}
		})
	}
}

func TestEnableAutoMergePreservesExistingRequest(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/acme/widget/pulls/42" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(`{"number":42,"base":{"ref":"main"},"auto_merge":{"merge_method":"merge"}}`))
	}))
	defer server.Close()

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithTransport(server.Client().Transport), github.WithURLs(&baseURL, &baseURL))
	require.NoError(t, err)
	c := &StackitGitHubClient{client: client, repo: Repo{Owner: "acme", Name: "widget"}}
	require.NoError(t, c.EnableAutoMerge(t.Context(), 42, MergeMethodSquash, "main"))
}

func TestEnableAutoMergeRefusesUnexpectedBase(t *testing.T) {
	t.Parallel()
	for _, base := range []string{"parent", ""} {
		t.Run(base, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"number":42,"node_id":"PR_42","base":{"ref":"` + base + `"}}`))
			}))
			defer server.Close()

			url := server.URL + "/"
			client, err := github.NewClient(github.WithTransport(server.Client().Transport), github.WithURLs(&url, &url))
			require.NoError(t, err)
			c := &StackitGitHubClient{client: client, repo: Repo{Owner: "acme", Name: "widget"}}
			require.ErrorIs(t, c.EnableAutoMerge(t.Context(), 42, MergeMethodSquash, "main"), ErrAutoMergeBaseMismatch)
		})
	}
}
