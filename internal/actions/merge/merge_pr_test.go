package merge

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/github"
)

// mockPRMergeAPI is a test double for prMergeAPI that records calls and returns configured responses.
type mockPRMergeAPI struct {
	mergeableState    *github.PRMergeableState
	mergeableStateErr error

	enableAutoMergeErr error

	waitForPRMergeErr error

	waitForMergeableState *github.PRMergeableState
	waitForMergeableErr   error

	mergePRErr error

	// Track calls
	mergePRCalled          bool
	enableAutoMergeCalled  bool
	waitForPRMergeCalled   bool
	waitForMergeableCalled bool
}

func (m *mockPRMergeAPI) getMergeableState(_ context.Context, _ github.GitCommandRunner, _ string) (*github.PRMergeableState, error) {
	return m.mergeableState, m.mergeableStateErr
}

func (m *mockPRMergeAPI) enableAutoMerge(_ context.Context, _ github.GitCommandRunner, _ string, _ github.MergeMethod) error {
	m.enableAutoMergeCalled = true
	return m.enableAutoMergeErr
}

func (m *mockPRMergeAPI) waitForPRMerge(_ context.Context, _ github.GitCommandRunner, _ string, _, _ time.Duration) error {
	m.waitForPRMergeCalled = true
	return m.waitForPRMergeErr
}

func (m *mockPRMergeAPI) waitForMergeable(_ context.Context, _ github.GitCommandRunner, _ string, _, _ time.Duration) (*github.PRMergeableState, error) {
	m.waitForMergeableCalled = true
	return m.waitForMergeableState, m.waitForMergeableErr
}

func (m *mockPRMergeAPI) mergePR(_ context.Context, _ string, _ github.MergeMethod) error {
	m.mergePRCalled = true
	return m.mergePRErr
}

// recordingProgress collects progress events for assertions.
type recordingProgress struct {
	events []ProgressEvent
}

func (r *recordingProgress) OnProgress(event ProgressEvent) {
	r.events = append(r.events, event)
}

func TestOrchestrateMerge(t *testing.T) {
	t.Parallel()

	const prNodeID = "PR_node123"
	baseOpts := MergePROptions{
		BranchName:  "feature-branch",
		PRNumber:    42,
		MergeMethod: github.MergeMethodSquash,
		Wait:        false,
	}

	t.Run("already merged PR returns success", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{State: "MERGED"},
		}
		events := &recordingProgress{}

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRMerged, outcome)
		require.Contains(t, events.events, ProgressEvent(PRAlreadyMergedEvent{PRNumber: 42}))
		require.False(t, api.mergePRCalled)
	})

	t.Run("closed PR returns error", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{State: "CLOSED"},
		}
		events := &recordingProgress{}

		_, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.Error(t, err)
		require.Contains(t, err.Error(), "CLOSED")
		require.Contains(t, err.Error(), "not open")
	})

	t.Run("UNKNOWN mergeability times out", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			api := &mockPRMergeAPI{mergeableState: &github.PRMergeableState{State: "OPEN", MergeStateText: "UNKNOWN"}}
			start := time.Now()
			_, err := orchestrateMerge(t.Context(), &recordingProgress{}, nil, api, baseOpts, prNodeID)
			require.ErrorContains(t, err, "still being calculated")
			require.Equal(t, time.Minute, time.Since(start))
			require.False(t, api.mergePRCalled)
		})
	})

	t.Run("not mergeable returns formatted error", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      false,
				MergeStateText: "DIRTY",
			},
		}
		events := &recordingProgress{}

		_, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.Error(t, err)
		require.Contains(t, err.Error(), "not mergeable")
		require.Contains(t, err.Error(), "DIRTY")
	})

	t.Run("CLEAN PR merges directly", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "CLEAN",
			},
		}
		events := &recordingProgress{}

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRMerged, outcome)
		require.True(t, api.mergePRCalled)
		require.False(t, api.enableAutoMergeCalled)
		require.Contains(t, events.events, ProgressEvent(PRMergedEvent{PRNumber: 42}))
	})

	t.Run("HAS_HOOKS PR merges directly", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "HAS_HOOKS",
			},
		}
		events := &recordingProgress{}

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRMerged, outcome)
		require.True(t, api.mergePRCalled)
	})

	t.Run("automerge enabled then wait", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
		}
		events := &recordingProgress{}
		opts := baseOpts
		opts.Wait = true

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, opts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRMerged, outcome)
		require.True(t, api.enableAutoMergeCalled)
		require.True(t, api.waitForPRMergeCalled)
		require.Contains(t, events.events, ProgressEvent(PRAutomergeEnabledEvent{PRNumber: 42}))
	})

	t.Run("automerge enabled fire-and-forget", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
		}
		events := &recordingProgress{}

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRAutomergeEnabled, outcome)
		require.True(t, api.enableAutoMergeCalled)
		require.False(t, api.waitForPRMergeCalled)
	})

	t.Run("unstable auto-merge refusal never triggers direct merge", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState:     &github.PRMergeableState{State: "OPEN", Mergeable: true, MergeStateText: "BLOCKED"},
			enableAutoMergeErr: github.ErrPRUnstableStatus,
		}
		_, err := orchestrateMerge(t.Context(), &recordingProgress{}, nil, api, baseOpts, prNodeID)
		require.ErrorIs(t, err, github.ErrPRUnstableStatus)
		require.False(t, api.mergePRCalled)
	})

	t.Run("automerge clean status race condition merges directly", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
			enableAutoMergeErr: github.ErrPRCleanStatus,
		}
		events := &recordingProgress{}

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRMerged, outcome)
		require.True(t, api.mergePRCalled)
		require.Contains(t, events.events, ProgressEvent(PRMergedEvent{PRNumber: 42}))
	})

	t.Run("automerge not enabled with wait polls then merges", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
			enableAutoMergeErr: github.ErrAutoMergeNotEnabled,
			waitForMergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "CLEAN",
			},
		}
		events := &recordingProgress{}
		opts := baseOpts
		opts.Wait = true

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, opts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRMerged, outcome)
		require.True(t, api.waitForMergeableCalled)
		require.True(t, api.mergePRCalled)
		require.Contains(t, events.events, ProgressEvent(PRMergedEvent{PRNumber: 42}))
	})

	t.Run("automerge not enabled without wait returns error", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
			enableAutoMergeErr: github.ErrAutoMergeNotEnabled,
		}
		events := &recordingProgress{}

		_, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.Error(t, err)
		require.Contains(t, err.Error(), "auto-merge is not enabled")
		require.Contains(t, err.Error(), "--wait")
		require.False(t, api.mergePRCalled)
	})

	// GitHub refuses auto-merge for any PR in a native Stack. Drain must still
	// get the PR merged: wait for it to become mergeable and merge it directly.
	t.Run("automerge unsupported for stacked PR with wait polls then merges", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
			enableAutoMergeErr: github.ErrAutoMergeUnsupportedForStack,
			waitForMergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "CLEAN",
			},
		}
		events := &recordingProgress{}
		opts := baseOpts
		opts.Wait = true

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, opts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRMerged, outcome)
		require.True(t, api.waitForMergeableCalled)
		require.True(t, api.mergePRCalled)
		require.Contains(t, events.events, ProgressEvent(PRWaitingForMergeableEvent{PRNumber: 42, Reason: AutoMergeUnsupportedForStack}))
	})

	t.Run("automerge unsupported for stacked PR without wait explains why", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
			enableAutoMergeErr: github.ErrAutoMergeUnsupportedForStack,
		}

		_, err := orchestrateMerge(t.Context(), &recordingProgress{}, nil, api, baseOpts, prNodeID)

		require.ErrorContains(t, err, "native GitHub Stack")
		require.ErrorContains(t, err, "--wait")
		require.False(t, api.mergePRCalled)
	})

	t.Run("automerge not enabled PR merged externally", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
			enableAutoMergeErr:  github.ErrAutoMergeNotEnabled,
			waitForMergeableErr: github.ErrPRAlreadyMerged,
		}
		events := &recordingProgress{}
		opts := baseOpts
		opts.Wait = true

		outcome, err := orchestrateMerge(t.Context(), events, nil, api, opts, prNodeID)

		require.NoError(t, err)
		require.Equal(t, MergePRMerged, outcome)
		require.Contains(t, events.events, ProgressEvent(PRMergedEvent{PRNumber: 42, External: true}))
		require.False(t, api.mergePRCalled)
	})

	t.Run("other automerge error passes through", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "BLOCKED",
			},
			enableAutoMergeErr: errors.New("unexpected GraphQL error"),
		}
		events := &recordingProgress{}

		_, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to enable automerge")
		require.Contains(t, err.Error(), "unexpected GraphQL error")
	})

	t.Run("direct merge failure returns error", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableState: &github.PRMergeableState{
				State:          "OPEN",
				Mergeable:      true,
				MergeStateText: "CLEAN",
			},
			mergePRErr: errors.New("merge conflict detected"),
		}
		events := &recordingProgress{}

		_, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to merge PR #42")
		require.Contains(t, err.Error(), "merge conflict detected")
	})

	t.Run("getMergeableState error returns wrapped error", func(t *testing.T) {
		t.Parallel()
		api := &mockPRMergeAPI{
			mergeableStateErr: errors.New("network timeout"),
		}
		events := &recordingProgress{}

		_, err := orchestrateMerge(t.Context(), events, nil, api, baseOpts, prNodeID)

		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to check PR mergeable state")
		require.Contains(t, err.Error(), "network timeout")
	})
}

func TestIsReadyToMerge(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		mergeStateText string
		expected       bool
	}{
		{name: "CLEAN is ready", mergeStateText: "CLEAN", expected: true},
		{name: "HAS_HOOKS is ready", mergeStateText: "HAS_HOOKS", expected: true},
		{name: "BLOCKED is not ready", mergeStateText: "BLOCKED", expected: false},
		{name: "BEHIND is not ready", mergeStateText: "BEHIND", expected: false},
		{name: "DIRTY is not ready", mergeStateText: "DIRTY", expected: false},
		{name: "UNKNOWN is not ready", mergeStateText: "UNKNOWN", expected: false},
		{name: "empty is not ready", mergeStateText: "", expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.expected, isReadyToMerge(tt.mergeStateText))
		})
	}
}

func TestFormatUnmergeableError(t *testing.T) {
	t.Parallel()

	t.Run("includes merge state text when present", func(t *testing.T) {
		t.Parallel()
		err := formatUnmergeableError(42, &github.PRMergeableState{
			MergeStateText: "DIRTY",
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "PR #42")
		require.Contains(t, err.Error(), "DIRTY")
		require.Contains(t, err.Error(), "not mergeable")
	})

	t.Run("generic message when merge state text is empty", func(t *testing.T) {
		t.Parallel()
		err := formatUnmergeableError(99, &github.PRMergeableState{
			MergeStateText: "",
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "PR #99")
		require.Contains(t, err.Error(), "not mergeable")
		require.NotContains(t, err.Error(), "()")
	})
}

type calculatingPR struct {
	mockPRMergeAPI
	start time.Time
	polls []time.Duration
}

func (p *calculatingPR) getMergeableState(context.Context, github.GitCommandRunner, string) (*github.PRMergeableState, error) {
	p.polls = append(p.polls, time.Since(p.start))
	if time.Since(p.start) >= 20*time.Second {
		return &github.PRMergeableState{State: "OPEN", MergeStateText: "CLEAN", Mergeable: true}, nil
	}
	return &github.PRMergeableState{State: "OPEN", MergeStateText: "UNKNOWN"}, nil
}

func TestMergeabilityBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		api := &calculatingPR{start: time.Now()}
		_, err := orchestrateMerge(t.Context(), &recordingProgress{}, nil, api, MergePROptions{}, "node")
		require.NoError(t, err)
		require.True(t, api.mergePRCalled)
		require.Equal(t, []time.Duration{0, time.Second, 3 * time.Second, 7 * time.Second, 15 * time.Second, 25 * time.Second}, api.polls)

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		api = &calculatingPR{start: time.Now()}
		_, err = getMergeableStateWithRetry(ctx, api, nil, "node")
		require.ErrorIs(t, err, context.Canceled)
	})
}
