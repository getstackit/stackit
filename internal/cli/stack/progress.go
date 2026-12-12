package stack

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/tui"
)

// progressResult reports interruption even when the action returned before
// sending a completion event. Preserve independent failures and timeouts.
func progressResult(cmd *cobra.Command, ctx context.Context, runner *tui.Runner, err error, message string) error {
	if errors.Is(ctx.Err(), context.Canceled) && (err == nil || errors.Is(err, context.Canceled)) {
		runner.Cleanup()
		cmd.PrintErrln(message)
		cmd.SilenceErrors = true
		return common.NewExitCodeError(130, context.Canceled)
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}
