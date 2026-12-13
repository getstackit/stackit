// Package branch provides CLI commands for managing branches in a stack.
package branch

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/app/actiondeps"

	"github.com/getstackit/stackit/internal/actions/absorb"
	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
)

// NewAbsorbCmd creates the absorb command
func NewAbsorbCmd() *cobra.Command {
	var (
		all          bool
		dryRun       bool
		force        bool
		patch        bool
		showConflict bool
		jsonOutput   bool
		restackMode  string
	)

	cmd := &cobra.Command{
		Use:   "absorb",
		Short: "Amend staged changes to the relevant commits in the current stack",
		Long: `Amend staged changes to the relevant commits in the current stack.

Relevance is calculated by checking the changes in each commit downstack from the current commit,
and finding the first commit that each staged hunk (consecutive lines of changes) can be applied to deterministically.
If there is no clear commit to absorb a hunk into, it will not be absorbed.

Prompts for confirmation before amending the commits, and restacks the branches upstack of the current branch.

CONFLICT RESOLUTION:
If absorb encounters a merge conflict, use 'stackit abort' to restore the original state.
Use --show-conflict to see the current conflict state and what changes were being applied.`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return common.Run(cmd, func(ctx *app.Context) error {
				deps := absorb.Deps{Stdout: os.Stdout, Engine: ctx.Engine, MutationDeps: actiondeps.Mutation(ctx)}

				// Handle conflict resolution flags
				if showConflict {
					return absorb.ShowConflict(ctx.Context, deps)
				}

				var confirm handler.Confirmer
				if ctx.Interactive {
					confirm = ctx.Prompts()
				}
				// Run absorb action
				return absorb.Action(ctx.Context, deps, absorb.Options{
					All:     all,
					DryRun:  dryRun,
					Force:   force,
					Patch:   patch,
					JSON:    jsonOutput,
					Restack: absorb.RestackMode(restackMode),
				}, confirm)
			})
		},
	}

	cmd.Flags().BoolVarP(&all, "all", "a", false, "Stage all unstaged tracked changes before absorbing. Unlike create and modify, this will not include untracked files, as file creations would never be absorbed.")
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "d", false, "Print which commits the hunks would be absorbed into, but do not actually absorb them.")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Do not prompt for confirmation; apply the hunks to the commits immediately.")
	cmd.Flags().BoolVarP(&patch, "patch", "p", false, "Pick hunks to stage before absorbing.")
	cmd.Flags().BoolVar(&showConflict, "show-conflict", false, "Show the current absorb conflict state")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print a JSON preview. Add --force to apply and report the result.")
	cmd.Flags().StringVar(&restackMode, "restack", string(absorb.RestackAll), "Restack scope after absorb: all, current, scope, none")

	return cmd
}
