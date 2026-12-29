//go:build unix

package subprocess

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The backgrounded sleep in each script inherits the captured stdout and
// outlives the shell, like the ssh behind a killed `git fetch`. Without a wait
// delay, Cmd.Run blocks until that sleep exits.
func TestRunDoesNotWaitForLeftoverProcesses(t *testing.T) {
	t.Parallel()

	const (
		delay = 100 * time.Millisecond
		// Well short of the 5s the leftover sleep holds the pipe.
		returnsWithin = 3 * time.Second
	)

	tests := []struct {
		name     string
		script   string
		timeout  time.Duration
		wantErr  bool
		wantText string
	}{
		{
			name:     "command killed at its deadline",
			script:   "echo started; sleep 5 & sleep 5",
			timeout:  time.Second,
			wantErr:  true,
			wantText: "started\n",
		},
		{
			name:     "successful command is not reported as failed",
			script:   "sleep 5 & echo finished",
			timeout:  time.Minute,
			wantText: "finished\n",
		},
		{
			name:     "failed command keeps its error",
			script:   "sleep 5 & echo broken; exit 3",
			timeout:  time.Minute,
			wantErr:  true,
			wantText: "broken\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), tt.timeout)
			t.Cleanup(cancel)

			var out bytes.Buffer
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", tt.script)
			cmd.Stdout = &out
			cmd.Stderr = &out

			start := time.Now()
			err := run(cmd, delay)
			require.Less(t, time.Since(start), returnsWithin)
			require.Equal(t, tt.wantText, out.String())
			if tt.wantErr {
				_, ok := errors.AsType[*exec.ExitError](err)
				require.True(t, ok, "want the command's exit error, got %v", err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestCombinedOutputCapturesBothStreams(t *testing.T) {
	t.Parallel()
	out, err := CombinedOutput(exec.CommandContext(t.Context(), "/bin/sh", "-c", "echo out; echo err >&2"))
	require.NoError(t, err)
	require.Equal(t, "out\nerr\n", string(out))
}
