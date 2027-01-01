package git_test

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
)

// cancelAfterPushLogger cancels the operation once its first push finishes.
type cancelAfterPushLogger struct {
	cancel context.CancelFunc
}

func (l *cancelAfterPushLogger) Debug(string, ...any) {}
func (l *cancelAfterPushLogger) Info(string, ...any)  {}

func (l *cancelAfterPushLogger) Trace(op string, _ int64, _ bool, _ error, _ ...slog.Attr) {
	if op == "git.push" {
		l.cancel()
	}
}

func TestRemoteRefCompatibilityCancellationRemovesProbeRef(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		withRemote bool
	}{
		{name: "after the remote accepted the push", withRemote: true},
		{name: "after the push failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			scene := testhelpers.NewSceneParallel(t, testhelpers.InitialCommitSceneSetup)
			if tt.withRemote {
				_, err := scene.Repo.CreateBareRemote("origin")
				require.NoError(t, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			runner := git.NewRunnerWithPath(scene.Dir, &cancelAfterPushLogger{cancel: cancel})

			err := runner.TestRemoteRefCompatibility(ctx)
			require.Equal(t, !tt.withRemote, err != nil)
			require.ErrorIs(t, ctx.Err(), context.Canceled)

			local, err := scene.Repo.RunGitCommandAndGetOutput("for-each-ref", "refs/stackit/metadata/")
			require.NoError(t, err)
			require.Empty(t, local)
			if tt.withRemote {
				remote, err := scene.Repo.RunGitCommandAndGetOutput("ls-remote", "origin", "refs/stackit/metadata/*")
				require.NoError(t, err)
				require.Empty(t, remote)
			}
		})
	}
}
