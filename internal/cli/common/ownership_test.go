package common

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/app"
)

func TestOwnershipWaitNotice(t *testing.T) {
	t.Setenv("STACKIT_DEMO", "")
	t.Setenv(gitHookNoWaitEnv, "")
	const notice = "Waiting for another Stackit command to release the worktree ownership lock...\n"
	tests := []struct {
		name    string
		timeout time.Duration
		quiet   bool
		asJSON  bool
		want    string
	}{
		{name: "brief contention", timeout: 500 * time.Millisecond},
		{name: "sustained contention", timeout: 3 * time.Second, want: notice},
		{name: "quiet", timeout: 3 * time.Second, quiet: true},
		{name: "json", timeout: 3 * time.Second, asJSON: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cwd := t.TempDir()
			gitDir := filepath.Join(cwd, ".git")
			require.NoError(t, os.Mkdir(gitDir, 0o700))
			release, err := tryOwnershipLock(filepath.Join(gitDir, "stackit-ownership.lock"), true)
			require.NoError(t, err)
			defer release()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tt.timeout)
				defer cancel()
				cmd := &cobra.Command{Use: "modify"}
				cmd.SetContext(ctx)
				cmd.Flags().Bool("json", tt.asJSON, "")
				var stdout, stderr bytes.Buffer
				cmd.SetOut(&stdout)
				cmd.SetErr(&stderr)

				err := RunWithOptions(cmd, app.GlobalOptions{Cwd: cwd, Quiet: tt.quiet}, func(*app.Context) error {
					t.Fatal("command ran without the ownership lock")
					return nil
				})
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.Empty(t, stdout.String())
				require.Equal(t, tt.want, stderr.String())
			})
		})
	}
}
