// Package stack provides CLI commands for operating on entire stacks.
package stack

import (
	"errors"

	"github.com/getstackit/stackit/internal/app/actiondeps"

	"github.com/getstackit/stackit/internal/term"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/impact"
	"github.com/getstackit/stackit/internal/actions/reorder"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/tui"
)

// NewReorderCmd creates the reorder command
func NewReorderCmd() *cobra.Command {
	var dryRun bool
	var order []string
	cmd := &cobra.Command{
		Use:   "reorder",
		Short: "Reorder branches between trunk and the current branch",
		Long: `Reorder branches between trunk and the current branch, restacking all of their descendants.

Opens an editor where you can reorder branches by moving around a line
corresponding to each branch. After saving and closing the editor, the
branches will be restacked in the new order.`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return common.Run(cmd, func(ctx *app.Context) error {
				opts := reorder.Options{Order: order}
				if dryRun {
					if len(order) == 0 && !term.IsInteractive() {
						return errors.New("provide --order bottom,middle,top for a non-interactive preview")
					}
					opts.Preview = func(branches []string) error {
						return common.Preview(cmd, ctx, impact.Request{Operation: "reorder", Order: branches})
					}
				} else if len(order) > 0 {
					return errors.New("--order requires --dry-run")
				}
				// The Bubble Tea editor needs a TTY; without one the action
				// falls back to editing the order as text in $EDITOR.
				if term.IsInteractive() {
					opts.Editor = tuiOrderEditor{}
				}
				return reorder.Action(ctx.Context, reorder.Deps{Engine: ctx.Engine, MutationDeps: actiondeps.Mutation(ctx)}, opts)
			})
		},
	}

	common.AddPreviewFlags(cmd, &dryRun)
	cmd.Flags().StringSliceVar(&order, "order", nil, "Preview a comma-separated branch order from bottom to tip")
	return cmd
}

// tuiOrderEditor implements reorder.OrderEditor with the Bubble Tea reorder view.
type tuiOrderEditor struct{}

func (tuiOrderEditor) EditOrder(branchesTipFirst []string, trunk string) ([]string, error) {
	newOrder, err := tui.RunReorderTUI(branchesTipFirst, trunk)
	if errors.Is(err, tui.ErrReorderCanceled) {
		return nil, reorder.ErrCanceled
	}
	return newOrder, err
}
