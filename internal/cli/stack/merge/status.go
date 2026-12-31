// Package merge provides CLI commands for merging stacked PRs.
package merge

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/mergestatus"
	"github.com/getstackit/stackit/internal/term"
	"github.com/getstackit/stackit/internal/tui/mergereport"
)

// NewStatusCmd creates the merge status subcommand.
// This command displays the shippability status of stacks without entering the merge wizard.
func NewStatusCmd() *cobra.Command {
	var showAll bool
	o := externalOptions{inspect: true}
	var jsonOutput bool

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show GitHub PR readiness and local stack status",
		Long: `Show which stacks are ready to merge, pending review, or blocked.

Include open GitHub PRs even without a local branch. By default, show whole
stacks containing your PRs or unpublished work. Use --all for the team.
If GitHub is unavailable, show local stacks with a warning.

Use ↑/↓ or j/k to browse, r to refresh and q to quit.
Use --no-interactive for a plain text snapshot.

Examples:
  stackit merge status         # Show your mergeable work
  stackit merge status --all   # Show entire team's mergeable work
  stackit merge status --json  # Machine-readable JSON output`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("pr") || cmd.Flags().Changed("branch") {
				o.json = jsonOutput
				valid := o.number > 0 && o.branch == "" || o.number == 0 && o.branch != ""
				if showAll || !valid {
					return externalError(cmd, o.json, fmt.Errorf("specify --pr or --branch alone"))
				}
				return runExternal(cmd, o)
			}
			return common.Run(cmd, func(ctx *app.Context) error {
				if !jsonOutput && ctx.Interactive && term.IsInteractive() {
					return mergereport.Run(ctx.Context, func(runCtx context.Context) (mergestatus.Report, error) {
						return loadStatus(runCtx, ctx, showAll)
					})
				}
				report, err := loadStatus(ctx.Context, ctx, showAll)
				if err != nil {
					return err
				}
				if jsonOutput {
					return printMergeStatusJSON(ctx.Output, report)
				}
				ctx.Output.Print(report.Text())
				return nil
			})
		},
	}

	cmd.Flags().BoolVar(&showAll, "all", false, "Show all team members' stacks (default: your stacks only)")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output as JSON for machine consumption")

	cmd.Flags().IntVar(&o.number, "pr", 0, "Inspect an external consolidation PR")
	cmd.Flags().StringVar(&o.branch, "branch", "", "Inspect a prepared member or utility branch")
	return cmd
}

func loadStatus(ctx context.Context, appCtx *app.Context, all bool) (mergestatus.Report, error) {
	snapshot := appCtx.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	tips := appCtx.Engine.BatchRevisions(ctx, engine.BranchesFromNames(appCtx.Engine, snapshot.BranchNames()))
	var inventory *github.MergeInventory
	var warning string
	if appCtx.GHRunner != nil && appCtx.GitHub() != nil {
		data, err := github.ReadMergeInventory(ctx, appCtx.GHRunner)
		if err == nil {
			inventory = &data
		} else {
			appCtx.Logger.Debug("merge status inventory: %v", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return mergestatus.Report{}, err
	}
	if inventory == nil {
		warning = "GitHub unavailable. Showing local stacks only. Check the remote and GitHub authentication."
	}
	report := mergestatus.Build(snapshot, tips, inventory, all)
	report.Warning = warning
	return report, nil
}
