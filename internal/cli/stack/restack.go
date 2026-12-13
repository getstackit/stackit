// Package stack provides CLI commands for operating on entire stacks.
package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/app/actiondeps"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/term"
	"github.com/getstackit/stackit/internal/tui/style"
)

// NewRestackCmd creates the restack command
func NewRestackCmd() *cobra.Command {
	var (
		branch             string
		downstack          bool
		only               bool
		upstack            bool
		allStacks          bool
		stacks             []string
		continueOnConflict bool
		parallel           bool
		jobs               int
		jsonOutput         bool
		verbose            bool
	)

	cmd := &cobra.Command{
		Use:   "restack",
		Short: "Ensure each branch in the current stack has its parent in its Git commit history, rebasing if necessary",
		Long: `Ensure each branch in the current stack has its parent in its Git commit history, rebasing if necessary.
If conflicts are encountered, you will be prompted to resolve them via an interactive Git rebase.`,
		Example: `  stackit restack --all-stacks
  stackit restack --branch feature --verbose`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return common.Run(cmd, func(ctx *app.Context) error {
				// Validation: only one scope flag at a time
				scopeFlags := 0
				if downstack {
					scopeFlags++
				}
				if only {
					scopeFlags++
				}
				if upstack {
					scopeFlags++
				}
				if scopeFlags > 1 {
					return errors.New("only one of --downstack, --only, or --upstack can be specified")
				}
				multiStack := allStacks || len(stacks) > 0
				if allStacks && len(stacks) > 0 {
					return errors.New("only one of --all-stacks or --stacks can be specified")
				}
				if multiStack && branch != "" {
					return errors.New("--branch cannot be used with --all-stacks or --stacks")
				}
				if multiStack && scopeFlags > 0 {
					return errors.New("--downstack, --only, and --upstack cannot be used with --all-stacks or --stacks")
				}
				// --jobs implies --parallel
				if jobs > 0 {
					parallel = true
				}
				if parallel && !multiStack {
					return errors.New("--parallel requires --all-stacks or --stacks")
				}

				// Determine target branch
				targetBranch := branch
				if targetBranch == "" && !multiStack {
					currentBranch := ctx.Engine.CurrentBranch(ctx.Context)
					if currentBranch == nil {
						return errors.New("not on a branch and --branch not specified")
					}
					targetBranch = currentBranch.Name()
				}

				// Determine scope based on flags
				rng := engine.StackRange{
					RecursiveParents:  !only && !upstack,   // Default or downstack
					IncludeCurrent:    true,                // Always include current
					RecursiveChildren: !only && !downstack, // Default or upstack
				}

				opts := actions.RestackOptions{
					BranchName:         targetBranch,
					Scope:              rng,
					AllStacks:          allStacks,
					StackRoots:         stacks,
					ContinueOnConflict: continueOnConflict,
					Parallel:           parallel,
					Jobs:               jobs,
					NonInteractive:     jsonOutput,
				}

				// Build the plan once. RestackAction reuses it so we don't
				// pay for engine.PlanRestack twice (~3 git ops per branch).
				deps := actiondeps.Restack(ctx)
				if jsonOutput {
					// Stdout carries only the JSON document. Plan-time hold
					// warnings are reported in its `held` field instead.
					deps.Out = output.NewNullOutput()
				}
				plan, err := actions.PlanRestack(ctx, deps, opts)
				if err != nil && !jsonOutput {
					return err
				}

				// JSON output mode
				if jsonOutput {
					cmd.SilenceErrors = true
					jsonHandler := NewJSONRestackHandler()
					if err == nil {
						err = actions.RestackAction(ctx, deps, plan, jsonHandler)
					}

					// Set error status if there was an error
					if err != nil {
						jsonHandler.SetError(err)
					}

					// Output JSON (includes error info if there was one)
					data, marshalErr := json.MarshalIndent(jsonHandler.Result, "", "  ")
					if marshalErr != nil {
						return fmt.Errorf("failed to marshal JSON: %w", marshalErr)
					}
					ctx.Output.Info("%s", string(data))

					// Return the error so exit code is non-zero on failure
					// (JSON output still contains full error details)
					return err
				}

				// Skip the TUI when the scope is empty — the runner would set
				// output to quiet, suppress the message, and only flash
				// bubbletea startup/teardown escape codes. A scope emptied by
				// worktree holds is incomplete, so the simple handler below
				// reports it instead.
				if !plan.HasBranches() && !plan.HasHolds() {
					ctx.Output.Info("No branches to restack.")
					return nil
				}

				// If every branch is already up-to-date, restack is a no-op
				// that only streams "up to date" lines. Skip the bubbletea TUI
				// in that case so its startup/teardown queries (kitty keyboard,
				// modifyOtherKeys, mode reports) don't leak as garbled text on
				// terminals that don't recognize them.
				if !plan.HasWork() {
					return actions.RestackAction(ctx, deps, plan, NewSimpleSyncHandler(ctx.Output))
				}

				if term.IsInteractive() {
					scope := RestackScope{
						Target:         targetBranch,
						Trunk:          ctx.Engine.Trunk().Name(),
						ExplicitBranch: branch != "",
						Only:           only,
						Upstack:        upstack,
						Downstack:      downstack,
						AllStacks:      allStacks,
						Stacks:         stacks,
					}
					ctx.Output.Info("%s", RestackHeadline(scope, plan.BranchCount()))
				}

				// Create runner (manages terminal state) and handler (processes events)
				runCtx, cancel := context.WithCancel(ctx.Context)
				defer cancel()
				runner, handler := newSyncUI(ctx.Output, ctx.Logger, cancel, SyncUIOptions{Verbose: verbose, BranchNames: ctx.Engine.AllBranches().Names()})
				defer runner.Cleanup()

				runErr := actions.RestackAction(runCtx, deps, plan, handler)
				return progressResult(cmd, runCtx, runner, runErr, "Restack interrupted. Check branch state with st tree.")
			})
		},
	}

	cmd.Flags().BoolVar(&verbose, "verbose", false, "In interactive (TTY) output, show full branch names and revision hashes. Piped output always shows full names.")
	cmd.Flags().StringVar(&branch, "branch", "", "Which branch to run this command from. Defaults to the current branch.")
	cmd.Flags().BoolVar(&downstack, "downstack", false, "Only restack this branch and its ancestors.")
	cmd.Flags().BoolVar(&only, "only", false, "Only restack this branch.")
	cmd.Flags().BoolVar(&upstack, "upstack", false, "Only restack this branch and its descendants.")
	cmd.Flags().BoolVar(&allStacks, "all-stacks", false, "Restack every independent stack rooted at trunk.")
	cmd.Flags().StringSliceVar(&stacks, "stacks", nil, "Restack specific independent stack roots (comma-separated).")
	cmd.Flags().BoolVar(&continueOnConflict, "continue-on-conflict", false, "Report restack conflicts without entering conflict resolution, continuing to independent stacks when possible.")
	cmd.Flags().BoolVarP(&parallel, "parallel", "p", false, "Run independent stack groups in parallel worktrees (requires --all-stacks or --stacks).")
	cmd.Flags().IntVarP(&jobs, "jobs", "j", 0, "Number of parallel jobs (default: number of CPUs). Implies --parallel.")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output results in JSON format.")

	return cmd
}

// RestackScope describes which branches a restack invocation targets, as the
// flags resolved them. It only feeds the interactive headline.
type RestackScope struct {
	Target         string   // resolved target branch; empty for multi-stack
	Trunk          string   // trunk branch name
	ExplicitBranch bool     // target came from --branch
	Only           bool     // --only
	Upstack        bool     // --upstack
	Downstack      bool     // --downstack
	AllStacks      bool     // --all-stacks
	Stacks         []string // --stacks roots
}

// Label names the restack scope for humans, e.g. "current stack" or
// "upstack from feat/api".
func (s RestackScope) Label() string {
	switch {
	case s.AllStacks:
		return "all stacks"
	case len(s.Stacks) == 1:
		return "stack " + style.DisplayBranchName(s.Stacks[0])
	case len(s.Stacks) > 1:
		names := make([]string, len(s.Stacks))
		for i, root := range s.Stacks {
			names[i] = style.DisplayBranchName(root)
		}
		return "stacks " + strings.Join(names, ", ")
	case s.Only:
		return style.DisplayBranchName(s.Target)
	case s.Upstack:
		return "upstack from " + style.DisplayBranchName(s.Target)
	case s.Downstack:
		return "downstack from " + style.DisplayBranchName(s.Target)
	case s.Target != "" && s.Target == s.Trunk:
		// Trunk's "stack" is every trunk-rooted branch.
		return "all stacks"
	case s.ExplicitBranch:
		return "stack containing " + style.DisplayBranchName(s.Target)
	default:
		return "current stack"
	}
}

// RestackHeadline is the line printed before the interactive restack UI.
func RestackHeadline(scope RestackScope, branchCount int) string {
	return fmt.Sprintf("Restacking %s · %d %s", scope.Label(), branchCount, actions.Pluralize("branch", branchCount))
}
