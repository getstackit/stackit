// Package branch provides CLI commands for managing branches in a stack.
package branch

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/getstackit/stackit/internal/actions/impact"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/modify"
	"github.com/getstackit/stackit/internal/actions/restack"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/app/actiondeps"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/term"
	"github.com/getstackit/stackit/internal/tui/core"
	"github.com/getstackit/stackit/internal/tui/style"
)

// NewModifyCmd creates the modify command
func NewModifyCmd() *cobra.Command {
	var (
		dryRun            bool
		all               bool
		commit            bool
		edit              bool
		interactiveRebase bool
		into              string
		message           string
		messageFile       string
		noEdit            bool
		patch             bool
		resetAuthor       bool
		update            bool
		verbose           int
	)

	cmd := &cobra.Command{
		Use:     "modify",
		Aliases: []string{},
		Short:   "Modify the current branch by amending its commit or creating a new commit",
		Long: `Modify the current branch by amending its commit or creating a new commit.

In a terminal, plain modify offers staging choices when the index is empty.
Automatically restacks descendants after the modification.

Examples:
  stackit modify -a -m "Updated feature"  # Stage all and amend with message
  stackit modify -a -F /tmp/msg           # Stage all and amend, reading message from a file
  stackit modify -a                       # Stage all and amend in place (keeps existing message)
  stackit modify -a -e                    # Stage all and amend (opens editor)
  stackit modify -p                       # Interactive patch staging then amend
  stackit modify -c -a -m "New commit"    # Create new commit instead of amending
  stackit modify --interactive-rebase     # Interactive rebase on branch commits
  stackit modify -a --into feature-a      # Amend a downstack ancestor without checking it out`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return common.Run(cmd, func(ctx *app.Context) error {
				resolvedMessage, err := common.ReadMessage(message, messageFile)
				if err != nil {
					return err
				}

				// --edit explicitly requests the editor; everything else amends in place.
				noEditFlag := noEdit || !edit

				// Run modify action
				deps := modify.Deps{
					Engine:       ctx.Engine,
					MutationDeps: actiondeps.Mutation(ctx),
					RepoRoot:     ctx.RepoRoot,
					Verify:       ctx.Verify,
				}
				if dryRun {
					if patch || interactiveRebase {
						return errors.New("stage patches before previewing a non-interactive modification")
					}
					deps.Preview = func(target string) error {
						return common.Preview(cmd, ctx, impact.Request{Operation: "modify", Target: target, All: all, Update: update})
					}
				}
				var restacked []string
				if term.IsInteractive() {
					deps.OnCommit = func(branch, previous string, created bool) {
						verb := "Amended"
						if created {
							verb = "Created a commit on"
						}
						line := fmt.Sprintf("%s %s %s", style.MarkSuccess(), verb, style.ColorBranchName(style.DisplayBranchName(branch)))
						if previous != "" {
							r := git.NewRunnerWithPath(ctx.RepoRoot, ctx.Logger)
							diff, err := r.ReadDiffs(ctx.Context, git.DiffStats, git.RevRange{Base: previous, Head: "HEAD"}).One()
							if err == nil && !diff.Empty {
								line += " · " + formatDiffStats(len(diff.Files), diff.Added, diff.Deleted)
							}
						}
						ctx.Output.Info("%s", line)
					}
					var stopNotice func()
					deps.OnRestackStart = func(count int) func() {
						stopNotice = delayedRestackNotice(core.ProgressDelay, func() {
							ctx.Output.Info("%s Restacking %d %s…", style.MarkProgress(), count, actions.Pluralize("descendant", count))
						})
						return stopNotice
					}
					report := deps.Restack.Executor.Report
					deps.Restack.Executor.Report = func(progress restack.Progress) {
						if stopNotice != nil {
							stopNotice()
						}
						if progress.Result == engine.RestackDone && !progress.Reparented && progress.RerereResolvedCount == 0 {
							restacked = append(restacked, style.DisplayBranchName(progress.Branch))
							return
						}
						report(progress)
					}
					deps.PromptStageChanges = func(tracked, untracked int) (git.StagingOptions, error) {
						target := into
						if target == "" {
							target = ctx.Engine.CurrentBranch(ctx.Context).Name()
						}
						graph := ctx.Engine.Graph(ctx.Context, engine.SortStrategyAlphabetical)
						n := len(graph.Upstack(ctx.Engine.GetBranch(target), engine.ExcludeCurrentBranch))
						title := "Amend " + target
						if commit {
							title = "Commit on " + target
						}
						if n > 0 {
							title += fmt.Sprintf(" · restack %d %s", n, actions.Pluralize("descendant", n))
						}
						return promptStaging(ctx, title, tracked, untracked, false)
					}
				}
				err = modify.Action(ctx.Context, deps, modify.Options{
					All:               all,
					Update:            update,
					Patch:             patch,
					CreateCommit:      commit,
					Message:           resolvedMessage,
					Edit:              edit,
					NoEdit:            noEditFlag,
					ResetAuthor:       resetAuthor,
					Verbose:           verbose,
					InteractiveRebase: interactiveRebase,
					Into:              into,
				})
				if len(restacked) > 2 {
					ctx.Output.Info("%s Restacked %d descendants", style.MarkSuccess(), len(restacked))
				} else if len(restacked) > 0 {
					ctx.Output.Info("%s Restacked %s", style.MarkSuccess(), strings.Join(restacked, ", "))
				}
				return err
			})
		},
	}

	// Add flags
	cmd.Flags().BoolVarP(&all, "all", "a", false, "Stage all changes before committing.")
	cmd.Flags().BoolVarP(&commit, "commit", "c", false, "Create a new commit instead of amending the current commit. If this branch has no commits, this command always creates a new commit.")
	cmd.Flags().BoolVarP(&edit, "edit", "e", false, "Open an editor to edit the commit message.")
	cmd.Flags().BoolVar(&interactiveRebase, "interactive-rebase", false, "Start a git interactive rebase on the commits in this branch. Ignores the staging/message flags; cannot be combined with --into.")
	cmd.Flags().StringVar(&into, "into", "", "Modify a downstack ancestor branch instead of the current branch, without checking it out first.")
	cmd.Flags().StringVarP(&message, "message", "m", "", "The message for the new or amended commit. If passed, no editor is opened.")
	cmd.Flags().StringVarP(&messageFile, "message-file", "F", "", "Read commit message from a file (use \"-\" for stdin). Mutually exclusive with --message.")
	cmd.Flags().BoolVarP(&noEdit, "no-edit", "n", false, "Don't modify the existing commit message. Takes precedence over --edit.")
	cmd.Flags().BoolVarP(&patch, "patch", "p", false, "Pick hunks to stage before committing.")
	cmd.Flags().BoolVar(&resetAuthor, "reset-author", false, "Set the author of the commit to the current user if amending.")
	cmd.Flags().BoolVarP(&update, "update", "u", false, "Stage all updates to tracked files before committing.")
	cmd.Flags().CountVarP(&verbose, "verbose", "v", "Show unified diff between the HEAD commit and what would be committed at the bottom of the commit message template.")

	_ = cmd.RegisterFlagCompletionFunc("into", common.CompleteBranches)

	common.AddPreviewFlags(cmd, &dryRun)
	return cmd
}

// Stop also waits for an in-flight notice before printing a result or prompt.
func delayedRestackNotice(delay time.Duration, show func()) func() {
	done := make(chan struct{})
	timer := time.AfterFunc(delay, func() { defer close(done); show() })
	return sync.OnceFunc(func() {
		if !timer.Stop() {
			<-done
		}
	})
}
