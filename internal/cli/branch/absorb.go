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
	"github.com/getstackit/stackit/internal/tui/absorbreview"
)

// absorbPrompts adds destination review to the standard confirmation prompt.
type absorbPrompts struct {
	handler.Confirmer
}

// Review lets the caller keep the matched commit, choose another branch tip,
// or leave a hunk in the index.
func (absorbPrompts) Review(proposals []absorb.Proposal, tips []absorb.Destination) ([]string, error) {
	return absorbreview.Prompt(proposals, tips)
}

// NewAbsorbCmd creates the absorb command
func NewAbsorbCmd() *cobra.Command {
	var (
		review       bool
		into         string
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
		Args:  cobra.NoArgs,
		Short: "Amend staged changes to the relevant commits in the current stack",
		Long: `Amend staged changes to the relevant commits in the current stack.

Work from the tip while addressing review feedback across several branches.
Stackit matches staged edits to the nearest commits that changed those lines.
Use --into to direct staged text changes, including new files, to the latest
commit on a specific branch in the current stack and scope.

By default absorb restacks all affected descendants and returns you to the
original branch. Unassigned changes stay staged.

Examples:
  stackit absorb --review
  stackit absorb --dry-run
  stackit absorb --into feat/auth
  stackit absorb --force --json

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
					confirm = absorbPrompts{ctx.Prompts()}
				}
				// Run absorb action
				return absorb.Action(ctx.Context, deps, absorb.Options{
					Review:  review,
					Into:    into,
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

	cmd.Flags().BoolVar(&review, "review", false, "Review destinations for every staged text hunk before confirming.")
	cmd.Flags().StringVar(&into, "into", "", "Amend staged text changes into this branch's latest commit.")
	_ = cmd.RegisterFlagCompletionFunc("into", common.CompleteBranches)
	cmd.Flags().BoolVarP(&all, "all", "a", false, "Stage all unstaged tracked changes before absorbing. Stage new files separately with git add.")
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "d", false, "Print which commits the hunks would be absorbed into, but do not actually absorb them.")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Do not prompt for confirmation; apply the hunks to the commits immediately.")
	cmd.Flags().BoolVarP(&patch, "patch", "p", false, "Pick hunks to stage before absorbing.")
	cmd.Flags().BoolVar(&showConflict, "show-conflict", false, "Show the current absorb conflict state")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print a JSON preview. Add --force to apply and report the result.")
	cmd.Flags().StringVar(&restackMode, "restack", string(absorb.RestackAll), "Restack scope after absorb: all, current, scope, none")

	return cmd
}
