package github

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const stackedMergeRefusal = `{"message":"Merging stacked PRs via this endpoint is not supported. Use the asynchronous merge endpoint instead.","status":"403"}`

// mergeStub serves the endpoints MergePullRequest touches for PR #7 on
// octo/widget. Each field is the raw response for that endpoint.
type mergeStub struct {
	syncStatus  int
	syncBody    string
	asyncStatus int
	asyncBody   string
	// pollBodies are returned in order by the merge-async result endpoint; the
	// last one repeats.
	pollBodies []string
}

type mergeStubCalls struct {
	async     atomic.Int32
	polls     atomic.Int32
	asyncBody atomic.Pointer[map[string]any]
}

func (s mergeStub) serve(t *testing.T) (*httptest.Server, *mergeStubCalls) {
	t.Helper()
	calls := &mergeStubCalls{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"number":7,"head":{"sha":"abc123"}}]`))
	})
	mux.HandleFunc("PUT /repos/octo/widget/pulls/7/merge", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(s.syncStatus)
		_, _ = w.Write([]byte(s.syncBody))
	})
	mux.HandleFunc("PUT /repos/octo/widget/pulls/7/merge-async", func(w http.ResponseWriter, r *http.Request) {
		calls.async.Add(1)
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var body map[string]any
		assert.NoError(t, json.Unmarshal(raw, &body))
		calls.asyncBody.Store(&body)
		w.WriteHeader(s.asyncStatus)
		_, _ = w.Write([]byte(s.asyncBody))
	})
	mux.HandleFunc("GET /repos/octo/widget/pulls/7/merge-async/req-1", func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.polls.Add(1))
		_, _ = w.Write([]byte(s.pollBodies[min(n, len(s.pollBodies))-1]))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, calls
}

func TestMergePullRequest_AsyncFallback(t *testing.T) {
	t.Parallel()

	const (
		pending = `{"status":"pending","details":{"uuid":"req-1"}}`
		merged  = `{"status":"merged","details":{"sha":"def456"}}`
	)
	fastPolling := asyncMergePolling{Interval: time.Millisecond, Timeout: time.Second}

	tests := []struct {
		name       string
		stub       mergeStub
		polling    asyncMergePolling
		wantErr    string
		wantAsync  int32
		wantPolled bool
	}{
		{
			name:      "synchronous merge succeeds without touching merge-async",
			stub:      mergeStub{syncStatus: http.StatusOK, syncBody: `{"merged":true}`},
			wantAsync: 0,
		},
		{
			name:      "unrelated 403 is reported, not retried asynchronously",
			stub:      mergeStub{syncStatus: http.StatusForbidden, syncBody: `{"message":"Resource not accessible by integration"}`},
			wantErr:   "Resource not accessible by integration",
			wantAsync: 0,
		},
		{
			name: "stacked PR accepted then polled until merged",
			stub: mergeStub{
				syncStatus: http.StatusForbidden, syncBody: stackedMergeRefusal,
				asyncStatus: http.StatusAccepted, asyncBody: pending,
				pollBodies: []string{pending, merged},
			},
			wantAsync:  1,
			wantPolled: true,
		},
		{
			name: "stacked PR merged immediately needs no polling",
			stub: mergeStub{
				syncStatus: http.StatusForbidden, syncBody: stackedMergeRefusal,
				asyncStatus: http.StatusOK, asyncBody: merged,
			},
			wantAsync: 1,
		},
		{
			name: "failed async merge surfaces GitHub's reason",
			stub: mergeStub{
				syncStatus: http.StatusForbidden, syncBody: stackedMergeRefusal,
				asyncStatus: http.StatusAccepted, asyncBody: pending,
				pollBodies: []string{`{"status":"failed","details":{"message":"Head branch was modified"}}`},
			},
			wantErr:    "asynchronous merge failed: Head branch was modified",
			wantAsync:  1,
			wantPolled: true,
		},
		{
			name: "enqueued merge is not reported as merged",
			stub: mergeStub{
				syncStatus: http.StatusForbidden, syncBody: stackedMergeRefusal,
				asyncStatus: http.StatusAccepted, asyncBody: pending,
				pollBodies: []string{`{"status":"enqueued","details":{"uuid":"req-1"}}`},
			},
			wantErr:    "added to the merge queue instead of merging",
			wantAsync:  1,
			wantPolled: true,
		},
		{
			name: "unexpected status is surfaced",
			stub: mergeStub{
				syncStatus: http.StatusForbidden, syncBody: stackedMergeRefusal,
				asyncStatus: http.StatusOK, asyncBody: `{"status":"mystery"}`,
			},
			wantErr:   `unexpected status "mystery"`,
			wantAsync: 1,
		},
		{
			name: "pending without a request id cannot be followed",
			stub: mergeStub{
				syncStatus: http.StatusForbidden, syncBody: stackedMergeRefusal,
				asyncStatus: http.StatusAccepted, asyncBody: `{"status":"pending"}`,
			},
			wantErr:   "no request id to follow",
			wantAsync: 1,
		},
		{
			name: "merge that never settles times out instead of hanging",
			stub: mergeStub{
				syncStatus: http.StatusForbidden, syncBody: stackedMergeRefusal,
				asyncStatus: http.StatusAccepted, asyncBody: pending,
				pollBodies: []string{pending},
			},
			polling:    asyncMergePolling{Interval: time.Millisecond, Timeout: 20 * time.Millisecond},
			wantErr:    "asynchronous merge still pending",
			wantAsync:  1,
			wantPolled: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv, calls := tt.stub.serve(t)
			polling := tt.polling
			if polling == (asyncMergePolling{}) {
				polling = fastPolling
			}

			err := mergePullRequest(t.Context(), clientForStub(t, srv), Repo{Owner: "octo", Name: "widget"}, "feature",
				MergePROptions{Method: MergeMethodSquash, CommitBody: "body"}, polling)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.wantAsync, calls.async.Load())
			require.Equal(t, tt.wantPolled, calls.polls.Load() > 0)
			if tt.wantAsync > 0 {
				require.Equal(t, map[string]any{
					"merge_method":   "squash",
					"merge_action":   "direct_merge",
					"sha":            "abc123",
					"commit_message": "body",
				}, *calls.asyncBody.Load(), "async merge must keep the method and pin the head the caller saw")
			}
		})
	}
}
