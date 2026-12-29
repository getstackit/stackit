// Package stack provides CLI commands for operating on entire stacks.
package stack

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/submit"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/term"
)

type submitFlags struct {
	opts        submit.Options
	stack       bool
	regenerate  bool
	cli         bool
	noLabels    bool
	noAssignees bool
	jsonOutput  bool
	verbose     bool
}

func addSubmitFlags(cmd *cobra.Command, f *submitFlags) {
	cmd.Flags().StringVar(&f.opts.Branch, "branch", "", "Which branch to run this command from. Defaults to the current branch.")
	cmd.Flags().BoolVarP(&f.stack, "stack", "s", false, "Submit descendants of the current branch in addition to its ancestors.")
	cmd.Flags().BoolVarP(&f.opts.Force, "force", "f", false, "Force push: overwrites the remote branch with your local branch. Otherwise defaults to --force-with-lease.")
	cmd.Flags().BoolVar(&f.opts.DryRun, "dry-run", false, "Reports the PRs that would be submitted and terminates. No branches are restacked or pushed and no PRs are opened or updated.")
	cmd.Flags().BoolVarP(&f.opts.Confirm, "confirm", "c", false, "Reports the PRs that would be submitted and asks for confirmation before pushing branches and opening/updating PRs.")
	cmd.Flags().BoolVarP(&f.opts.UpdateOnly, "update-only", "u", false, "Only push branches and update PRs for branches that already have PRs open.")
	cmd.Flags().BoolVar(&f.opts.Always, "always", false, "Always push updates, even if the branch has not changed.")
	cmd.Flags().BoolVar(&f.regenerate, "regenerate", false, "Regenerate PR titles and descriptions from commits, overwriting existing text. Asks first when run in a terminal.")
	cmd.Flags().BoolVar(&f.opts.Restack, "restack", false, "Restack branches before submitting.")
	cmd.Flags().BoolVarP(&f.opts.Draft, "draft", "d", false, "If set, all new PRs will be created in draft mode.")
	cmd.Flags().BoolVarP(&f.opts.Publish, "publish", "p", false, "If set, publishes all PRs being submitted.")
	cmd.Flags().BoolVarP(&f.opts.Edit, "edit", "e", false, "Input metadata for all PRs interactively.")
	cmd.Flags().BoolVar(&f.opts.EditTitle, "edit-title", false, "Input the PR title interactively.")
	cmd.Flags().BoolVar(&f.opts.EditDescription, "edit-description", false, "Input the PR description interactively.")
	cmd.Flags().BoolVarP(&f.opts.NoEdit, "no-edit", "n", false, "Don't edit any PR fields inline.")
	cmd.Flags().BoolVar(&f.opts.NoEditTitle, "no-edit-title", false, "Don't prompt for the PR title.")
	cmd.Flags().BoolVar(&f.opts.NoEditDescription, "no-edit-description", false, "Don't prompt for the PR description.")
	cmd.Flags().StringVar(&f.opts.Reviewers, "reviewers", "", "If set without an argument, prompt to manually set reviewers. Alternatively, accepts a comma separated string of reviewers.")
	cmd.Flags().StringVar(&f.opts.TeamReviewers, "team-reviewers", "", "Comma separated list of team slugs.")
	cmd.Flags().BoolVar(&f.opts.MergeWhenReady, "merge-when-ready", false, "Enable GitHub auto-merge for submitted PRs that target trunk, including unchanged PRs. Stacked PRs get it on a later submit, once their parent lands.")
	cmd.Flags().BoolVar(&f.opts.RerequestReview, "rerequest-review", false, "Rerequest review from current reviewers.")
	cmd.Flags().BoolVarP(&f.opts.View, "view", "v", false, "Open the PR in your browser after submitting.")
	cmd.Flags().BoolVarP(&f.opts.Web, "web", "w", false, "Open a web browser to edit PR metadata.")
	cmd.Flags().StringVar(&f.opts.Comment, "comment", "", "Add a comment on the PR with the given message.")
	cmd.Flags().StringVarP(&f.opts.TargetTrunk, "target-trunk", "t", "", "Which trunk to open PRs against on remote.")
	cmd.Flags().BoolVar(&f.opts.IgnoreOutOfSyncTrunk, "ignore-out-of-sync-trunk", false, "Perform the submit operation even if the trunk branch is out of sync with its upstream branch.")
	cmd.Flags().BoolVar(&f.cli, "cli", false, "Edit PR metadata via the CLI instead of on web.")
	cmd.Flags().BoolVar(&f.noLabels, "no-labels", false, "Don't apply default labels from config.")
	cmd.Flags().BoolVar(&f.noAssignees, "no-assignees", false, "Don't apply default assignees from config.")
	cmd.Flags().BoolVar(&f.jsonOutput, "json", false, "Output the plan and per-branch results as JSON.")
	cmd.Flags().BoolVar(&f.verbose, "verbose", false, "Show the full branch-by-branch submission plan and results.")
	cmd.Flags().BoolVar(&f.opts.CreateGitHubStack, "with-native-stack", false, "Sync native GitHub Stack metadata once (or enable github.stack for eligible submits).")
}

func executeSubmit(cmd *cobra.Command, f *submitFlags) error {
	return common.Run(cmd, func(ctx *app.Context) error {
		cfg := ctx.Config
		opts := f.opts
		opts.StackRange = engine.StackRangeDownstack(engine.IncludeCurrentBranch)
		if f.stack {
			opts.StackRange = engine.StackRangeFull()
		}
		opts.Confirm = opts.Confirm || regenerateNeedsConfirm(f, term.IsInteractive())
		opts.Text = prTextSource(f.regenerate)
		opts.SubmitFooter = cfg.SubmitFooter()
		opts.ConfigDraft = cfg.SubmitDraft()
		opts.ConfigGitHubStack = cfg.GitHubStack()
		opts.ConfigWeb = cfg.SubmitWeb()
		opts.ConfigReviewers = cfg.SubmitReviewers()
		if !f.noLabels {
			opts.ConfigLabels = cfg.SubmitLabels()
		}
		if !f.noAssignees {
			opts.ConfigAssignees = cfg.SubmitAssignees()
		}

		if f.jsonOutput {
			cmd.SilenceErrors = true
			// Keep stdout a single document. Pruned branches carry their
			// reason in the result instead of a human warning before the JSON.
			deps := common.SubmitDeps(ctx)
			deps.Out = output.NewNullOutput()
			deps.Restack.Out = deps.Out
			deps.PRSync.Log = deps.Out
			result, err := submit.Run(ctx.Context, deps, opts, nil)
			data, marshalErr := json.MarshalIndent(result, "", "  ")
			if marshalErr != nil {
				return fmt.Errorf("failed to marshal JSON: %w", marshalErr)
			}
			ctx.Output.Info("%s", string(data))
			return err
		}

		// Action is the single source of truth for what to submit. The runner
		// starts lazily (when the submission phase begins), so calling Action
		// unconditionally no longer flashes the TUI when there's nothing to do.
		verbosity := SubmitCompact
		// Show the affected branches before asking for confirmation.
		if f.verbose || f.opts.DryRun || opts.Confirm {
			verbosity = SubmitVerbose
		}
		runCtx, cancel := context.WithCancel(ctx.Context)
		defer cancel()
		runner, handler, stop := newSubmitUI(ctx.Output, ctx.Logger, verbosity, cancel)
		defer stop()
		runErr := submit.Action(runCtx, common.SubmitDeps(ctx), opts, handler)
		return progressResult(cmd, runCtx, runner, runErr, "Submit interrupted. Check PRs before retrying.")
	})
}

// prTextSource maps --regenerate onto where submit takes PR text from.
func prTextSource(regenerate bool) submit.PRTextSource {
	if regenerate {
		return submit.PRTextRegenerate
	}
	return submit.PRTextExisting
}

// regenerateNeedsConfirm reports whether --regenerate should ask before
// writing. It overwrites PR text people may have written by hand, so in a
// terminal the replacement is shown and confirmed first. Dry runs and JSON
// write nothing or cannot prompt; --no-interactive opts out.
func regenerateNeedsConfirm(f *submitFlags, interactive bool) bool {
	return f.regenerate && interactive && !f.opts.DryRun && !f.jsonOutput
}

// NewSubmitCmd creates the submit command
func NewSubmitCmd() *cobra.Command {
	f := &submitFlags{}

	cmd := &cobra.Command{
		Use:   "submit",
		Short: "Idempotently force push all branches in the current stack and create/update pull requests",
		Long: `Idempotently force push all branches in the current stack from trunk to the current branch to GitHub,
creating or updating distinct pull requests for each. Validates that branches are properly restacked before submitting,
and fails if there are conflicts. Blocks force pushes to branches that overwrite branches that have changed since
you last submitted or got them. Opens an interactive prompt that allows you to input pull request metadata.

Examples:
  stackit submit                          # Submit the current branch and its ancestors
  stackit submit --stack                  # Also submit the branches above it
  stackit submit --regenerate --dry-run   # Preview PR text rebuilt from current commits
  stackit submit --regenerate             # Replace PR titles and descriptions (asks first in a terminal)`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return executeSubmit(cmd, f)
		},
	}

	addSubmitFlags(cmd, f)

	return cmd
}

// NewSsCmd creates the ss command, which is an alias for submit --stack
func NewSsCmd() *cobra.Command {
	f := &submitFlags{}

	cmd := &cobra.Command{
		Use:          "ss",
		Hidden:       true, // Hide from main help to avoid clutter, but keep as alias
		Short:        "Alias for submit --stack",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f.stack = true
			return executeSubmit(cmd, f)
		},
	}

	addSubmitFlags(cmd, f)

	return cmd
}
