package cli

import (
	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/impact"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
)

func newImpactCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "impact [branch]", Short: "List branches, pull requests and dependent worktrees affected by changing a branch", Args: cobra.MaximumNArgs(1), SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		return common.Run(cmd, func(ctx *app.Context) error {
			req := impact.Request{Operation: "impact"}
			if len(args) > 0 {
				req.Target = args[0]
			}
			return common.Preview(cmd, ctx, req)
		})
	}}
	cmd.Flags().Bool("json", false, "Print the report as JSON")
	return cmd
}
