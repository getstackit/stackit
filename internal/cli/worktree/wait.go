package worktree

import (
	"encoding/json"
	"time"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
)

func newWaitCmd() *cobra.Command {
	var scope string
	var timeout time.Duration
	var asJSON, compare bool
	cmd := &cobra.Command{Use: "wait --scope <scope>", Short: "Wait for a snapshot of worktree sessions and report outstanding work", Args: cobra.NoArgs, SilenceUsage: true, RunE: func(cmd *cobra.Command, _ []string) error {
		return common.Run(cmd, func(ctx *app.Context) error {
			report, err := worktree.Wait(ctx.Context, DepsFrom(ctx), scope, timeout, compare)
			if err != nil {
				return common.NewExitCodeError(2, err)
			}
			if asJSON {
				if err := json.NewEncoder(cmd.OutOrStdout()).Encode(report); err != nil {
					return err
				}
			} else {
				for _, e := range report.Worktrees {
					renderWorktreeEntry(ctx, e, "", "")
				}
				ctx.Output.Info("%s · %d sessions · %d need attention", report.Status, len(report.Worktrees), len(report.Attention))
				if report.Conflicts != nil {
					report.Conflicts.Print(ctx.Output)
				}
			}
			if code := report.ExitCode(); code != 0 {
				cmd.SilenceErrors = true
				return common.NewExitCodeError(code, nil)
			}
			return nil
		})
	}}
	cmd.Flags().StringVarP(&scope, "scope", "s", "", "Only include sessions registered in this scope at startup")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Maximum wait for workers, e.g. 30m (default unlimited)")
	cmd.Flags().BoolVar(&compare, "conflicts", false, "Also compare the selected worktrees on completion")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print JSON")
	return cmd
}
