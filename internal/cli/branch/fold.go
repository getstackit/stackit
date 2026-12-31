// Package branch provides CLI commands for managing branches in a stack.
package branch

import (
	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/app/actiondeps"

	"github.com/getstackit/stackit/internal/actions/fold"
	"github.com/getstackit/stackit/internal/actions/impact"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
)

// NewFoldCmd creates the fold command
func NewFoldCmd() *cobra.Command {
	var (
		keep       bool
		allowTrunk bool
		dryRun     bool
	)

	cmd := &cobra.Command{
		Use:   "fold",
		Short: "Fold a branch's changes into its parent",
		Long: `Fold a branch's changes into its parent, update dependencies of descendants
of the new combined branch, and restack.

This is useful when you have a branch that is no longer needed and you want to
combine its changes with its parent branch.

If the parent of the current branch is the trunk (e.g., main), you must provide
the --allow-trunk flag, as this will modify your local trunk branch directly.

This command does not perform any action on GitHub or the remote repository.
If you fold a branch with an open pull request, you will need to manually
close the pull request.`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return common.Run(cmd, func(ctx *app.Context) error {
				handler := NewSimpleFoldHandler(ctx.Output)

				// Run fold action
				asJSON, _ := cmd.Flags().GetBool("json")
				return fold.Action(ctx.Context, fold.Deps{JSON: asJSON, Preview: func() error { return common.Preview(cmd, ctx, impact.Request{Operation: "fold", Keep: keep}) }, Engine: ctx.Engine, MutationDeps: actiondeps.Mutation(ctx)}, fold.Options{
					Keep:       keep,
					AllowTrunk: allowTrunk,
					DryRun:     dryRun,
				}, handler)
			})
		},
	}

	// Add flags
	cmd.Flags().BoolVarP(&keep, "keep", "k", false, "Keeps the name of the current branch instead of using the name of its parent.")
	cmd.Flags().BoolVar(&allowTrunk, "allow-trunk", false, "Allows folding into the trunk branch (e.g., main).")
	common.AddPreviewFlags(cmd, &dryRun)

	return cmd
}
