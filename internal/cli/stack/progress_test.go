package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/cli/common"
)

func TestProgressResult(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	for _, actionErr := range []error{nil, fmt.Errorf("fetch: %w", context.Canceled)} {
		cmd := &cobra.Command{}
		var stderr bytes.Buffer
		cmd.SetErr(&stderr)
		err := progressResult(cmd, ctx, nil, actionErr, "Sync interrupted.")
		require.ErrorIs(t, err, context.Canceled)
		var exit *common.ExitCodeError
		require.ErrorAs(t, err, &exit)
		require.Equal(t, 130, exit.ExitCode())
		require.True(t, cmd.SilenceErrors)
		require.Equal(t, "Sync interrupted.\n", stderr.String())
	}

	cmd := &cobra.Command{}
	failure := errors.New("fetch rejected")
	require.ErrorIs(t, progressResult(cmd, ctx, nil, failure, ""), failure)
	require.ErrorIs(t, progressResult(cmd, t.Context(), nil, context.DeadlineExceeded, ""), context.DeadlineExceeded)
	require.NoError(t, progressResult(cmd, t.Context(), nil, nil, ""))
	require.False(t, cmd.SilenceErrors)
}
