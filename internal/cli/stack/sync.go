// Package stack provides CLI commands for operating on entire stacks.
package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/sync"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui/style"
)

// NewSyncCmd creates the sync command
func NewSyncCmd() *cobra.Command {
	var (
		all        bool
		force      bool
		allStacks  bool
		restack    bool
		noRestack  bool
		dryRun     bool
		jsonOutput bool
		verbose    bool
	)

	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync all branches with remote",
		Long: `Sync all branches with remote, prompting to delete any branches for PRs that have been merged or closed.
Restacks branches that were reparented during sync. Use --restack to restack all branches in the current stack.
If trunk cannot be fast-forwarded to match remote, overwrites trunk with the remote version.`,
		Example: `  stackit sync --dry-run --restack --all-stacks --json
  stackit sync --restack --all-stacks --verbose`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Validate --json requires --dry-run
			if allStacks && !restack {
				return errors.New("--all-stacks requires --restack")
			}
			if jsonOutput && !dryRun {
				return errors.New("--json requires --dry-run")
			}

			return common.Run(cmd, func(ctx *app.Context) error {
				opts := sync.Options{
					All:       all,
					Force:     force,
					Restack:   restack,
					AllStacks: allStacks,
					NoRestack: noRestack,
					DryRun:    dryRun,
				}

				// --dry-run is a read-only PREVIEW. Compute the plan from the
				// current (remote-aware) state and render it without ever calling
				// sync.Action, so nothing is fast-forwarded, deleted, restacked,
				// or pushed to GitHub. This is the whole contract of --dry-run.
				if dryRun {
					remoteCtx, cancelRemote := ctx.RemoteOperationContext()
					plan, err := sync.PlanDryRun(remoteCtx, common.SyncDeps(ctx), opts)
					cancelRemote()
					if err != nil {
						return err
					}
					if jsonOutput {
						return renderSyncDryRunJSON(ctx.Output, plan.Result())
					}
					renderSyncDryRunText(ctx.Output, plan)
					return nil
				}

				// Check for uncommitted changes BEFORE starting TUI to avoid
				// terminal control codes leaking on early error exit
				if ctx.Reader().HasUncommittedChanges(ctx.Context) && !ctx.InManagedWorktree {
					return errors.New("you have uncommitted changes. Please commit or stash them before syncing")
				}

				// Create runner (manages terminal state) and handler (processes events)
				runCtx, cancel := context.WithCancel(ctx.Context)
				defer cancel()
				runner, handler := newSyncUI(ctx.Output, ctx.Logger, cancel, SyncUIOptions{
					Verbose: verbose, BranchNames: ctx.Engine.AllBranches().Names(),
					CurrentBranch: ctx.Engine.CurrentBranchName(ctx.Context),
				})
				defer runner.Cleanup()

				// Run sync action with handler
				runErr := sync.Action(runCtx, common.SyncDeps(ctx), opts, handler)
				return progressResult(cmd, runCtx, runner, runErr, "Sync interrupted. Check branch state with st tree.")
			})
		},
	}

	cmd.Flags().BoolVar(&verbose, "verbose", false, "In interactive (TTY) output, show full branch names and revision hashes. Piped output always shows full names.")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "Sync branches across all configured trunks")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Don't prompt for confirmation before overwriting or deleting a branch")
	cmd.Flags().BoolVar(&restack, "restack", false, "Restack all branches in the current stack")
	cmd.Flags().BoolVar(&allStacks, "all-stacks", false, "Expand --restack across all stacks on the current trunk")
	cmd.Flags().BoolVar(&noRestack, "no-restack", false, "Skip restacking branches entirely")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview what sync would do without making any changes")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output in JSON format (requires --dry-run)")

	cmd.MarkFlagsMutuallyExclusive("restack", "no-restack")
	return cmd
}

// renderSyncDryRunJSON prints the dry-run snapshot as indented JSON. The shape
// is a stable contract for scripting, so keep it byte-compatible.
func renderSyncDryRunJSON(out output.Output, result sync.DryRunResult) error {
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}
	out.Info("%s", string(data))
	return nil
}

// renderSyncDryRunText prints a human-readable preview of what a sync would do,
// mirroring the live run's shape: grouped sections, then a one-line summary, then
// the command to apply it. Secondary detail (target revision, deletion reason,
// restack parent) is dimmed so branch names stay scannable.
func renderSyncDryRunText(out output.Output, plan sync.DryRunPlan) {
	out.Info("🔍 Dry run — no changes will be made.")

	printed := false

	if plan.PullBranch != "" {
		out.Newline()
		out.Info("Would pull from remote:")
		line := "  " + style.ColorBranchName(plan.PullBranch)
		if plan.PullRevision != "" {
			line += " → " + style.ColorDim(plan.PullRevision)
		}
		out.Info("%s", line)
		printed = true
	}

	if len(plan.Clean) > 0 {
		out.Newline()
		out.Info("Would delete (merged or closed PRs):")
		for _, c := range plan.Clean {
			line := "  " + style.ColorBranchName(c.Branch)
			if c.Reason != "" {
				line += " " + style.ColorDim("("+c.Reason+")")
			}
			out.Info("%s", line)
		}
		printed = true
	}

	if len(plan.Restack) > 0 {
		out.Newline()
		out.Info("Would restack:")
		for _, r := range plan.Restack {
			line := "  " + style.ColorBranchName(r.Branch)
			if r.Parent != "" {
				line += " " + style.ColorDim("on "+r.Parent)
			}
			out.Info("%s", line)
		}
		printed = true
	}

	if len(plan.CheckoutHolds) > 0 {
		out.Newline()
		out.Info("Would keep these branches%s", common.WorktreeHints(plan.CheckoutHolds, "st sync", "  "))
		printed = true
	}

	if len(plan.SkippedStacks) > 0 {
		out.Newline()
		out.Info("Skipped stacks:")
		for _, hold := range plan.SkippedStacks {
			out.Info("  %s %s", style.ColorBranchName(hold.StackRoot), style.ColorDim("("+hold.Reason+")"))
		}
		printed = true
	}

	if plan.TrunkStateUnknown {
		out.Newline()
		out.Warn("Could not determine whether trunk is behind its remote; fetch and retry.")
		printed = true
	}

	if !printed {
		out.Newline()
		out.Info("Everything is up to date — sync would make no changes.")
		return
	}

	out.Newline()
	if summary := dryRunSummaryLine(plan); summary != "" {
		out.Info("Summary: %s", summary)
	}
	if plan.PullBranch == "" && len(plan.Clean) == 0 && len(plan.Restack) == 0 && len(plan.CheckoutHolds) > 0 {
		return
	}
	apply := "stackit sync"
	if plan.RestackRequested {
		apply += " --restack"
		if plan.AllStacks {
			apply += " --all-stacks"
		}
	} else if plan.NoRestack {
		apply += " --no-restack"
	}
	out.Info("Run %s to apply.", style.ColorCyan(apply))
}

// dryRunSummaryLine renders the one-line "would …" tally that mirrors the live
// sync's "✅ Summary:" line, so a preview and a real run read the same shape.
func dryRunSummaryLine(plan sync.DryRunPlan) string {
	var parts []string
	if plan.PullBranch != "" {
		parts = append(parts, "pull trunk")
	}
	if n := len(plan.Clean); n > 0 {
		parts = append(parts, fmt.Sprintf("delete %d", n))
	}
	if n := len(plan.Restack); n > 0 {
		parts = append(parts, fmt.Sprintf("restack %d", n))
	}
	if n := len(plan.CheckoutHolds); n > 0 {
		parts = append(parts, fmt.Sprintf("hold %d", n))
	}
	if n := len(plan.SkippedStacks); n > 0 {
		parts = append(parts, fmt.Sprintf("skip %d %s", n, actions.Pluralize("stack", n)))
	}
	if len(parts) == 0 {
		return ""
	}
	return "would " + strings.Join(parts, ", ")
}
