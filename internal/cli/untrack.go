package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/untrack"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/term"
	"github.com/getstackit/stackit/internal/tui"
	"github.com/getstackit/stackit/internal/tui/style"
)

// newUntrackCmd creates the untrack command
func newUntrackCmd() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "untrack [branch]",
		Short: "Stop tracking a branch with stackit",
		Long: `Stop tracking the current (or provided) branch with stackit.
If the branch has children, they will also be untracked.`,
		SilenceUsage:      true,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: common.CompleteBranches,
		RunE: func(cmd *cobra.Command, args []string) error {
			return common.Run(cmd, func(ctx *app.Context) error {
				branchName, err := common.ResolveBranchArg(ctx, args, errors.ErrNotOnBranch)
				if err != nil {
					return err
				}

				// Execute untrack action
				confirm := func(branch string, count int) (bool, error) {
					if !term.IsInteractive() {
						return true, nil
					}
					msg := fmt.Sprintf("Branch %s has %d tracked descendants. Untrack all of them?", style.ColorBranchName(branch), count)
					answer, err := tui.PromptSelect(msg, []tui.SelectOption{{Label: "Yes", Value: "yes"}, {Label: "No", Value: "no"}}, 0)
					return answer == "yes", err
				}
				return untrack.Action(ctx.Context, untrack.Deps{Engine: ctx.Engine, Out: ctx.Output}, untrack.Options{
					BranchName: branchName,
					Force:      force,
				}, confirm)
			})
		},
	}

	// Add flags
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Will not prompt for confirmation before untracking a branch with children")

	return cmd
}
