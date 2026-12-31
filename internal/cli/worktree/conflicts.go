package worktree

import (
	"encoding/json"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
)

func newConflictsCmd() *cobra.Command {
	var asJSON bool
	var scope string
	cmd := &cobra.Command{
		Use:          "conflicts [name]",
		Short:        "Check managed worktrees for overlapping paths and potential merge conflicts",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return common.Run(cmd, func(ctx *app.Context) error {
				var selector string
				if len(args) > 0 {
					selector = args[0]
				}
				report, err := worktree.ScopedConflicts(ctx.Context, ctx.Engine, selector, scope)
				if err != nil {
					return err
				}
				if asJSON {
					return json.NewEncoder(cmd.OutOrStdout()).Encode(report)
				}
				report.Print(ctx.Output)
				return nil
			})
		},
	}
	cmd.Flags().StringVarP(&scope, "scope", "s", "", "Compare only worktrees in this scope")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output in JSON format")
	return cmd
}
