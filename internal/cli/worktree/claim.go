package worktree

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/session"
)

func newClaimCmd() *cobra.Command {
	var opts session.ClaimOptions
	var asJSON bool
	cmd := &cobra.Command{Use: "claim <name>", Short: "Register or resume work in place under a live process", Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		return common.Run(cmd, func(ctx *app.Context) error {
			list, err := worktree.ListAction(ctx.Context, DepsFrom(ctx), worktree.ListOptions{Selector: worktree.WorktreeSelector(args[0])})
			if err != nil {
				return err
			}
			if len(list.Worktrees) != 1 {
				return errors.New("expected one managed worktree")
			}
			e := list.Worktrees[0]
			if !e.Lifecycle.Exists() || e.Lifecycle.NeedsRepair() {
				return errors.New("repair the worktree before claiming it")
			}
			opts.Branch = e.CurrentBranch
			opts.Revision, err = git.NewRunnerWithPath(e.Path.String(), ctx.Logger).Run(ctx.Context, "rev-parse", "HEAD")
			if err != nil {
				return err
			}
			r, err := session.Claim(e.Path, opts)
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(r)
			}
			ctx.Output.Info("%s · %s · %s", e.Path, r.ID, sessionSummary(r))
			return nil
		})
	}}
	cmd.Flags().IntVar(&opts.PID, "pid", os.Getppid(), "Owner process ID (defaults to the calling process)")
	cmd.Flags().StringVar(&opts.Tool, "agent", "external", "Agent or tool name")
	cmd.Flags().StringVar(&opts.Task, "task", "", "Optional task reference")
	cmd.Flags().StringVar(&opts.Renew, "renew", "", "Record activity for this external session ID")
	cmd.Flags().StringVar(&opts.Release, "release", "", "Mark this external session ID complete")
	cmd.MarkFlagsMutuallyExclusive("renew", "release")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print session JSON")
	return cmd
}
