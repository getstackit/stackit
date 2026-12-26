package merge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	action "github.com/getstackit/stackit/internal/actions/merge"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/pr"
	"github.com/getstackit/stackit/internal/tui"
)

type externalOptions struct {
	refresh, withdrawn, inspect, prepare, abort, dry, yes, json bool
	branch, head                                                string
	number                                                      int
}

func newRefreshCmd() *cobra.Command {
	o := externalOptions{refresh: true}
	cmd := &cobra.Command{Use: "refresh", Short: "Reuse a clean external preparation or replace withdrawn work", SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 0 || o.number <= 0 || !pr.FullOID(o.head) {
			return externalError(cmd, o.json, errors.New("expected --pr and --head with the full prepared commit ID"))
		}
		if !o.dry && !o.yes {
			return writePermissionError(cmd.OutOrStdout(), o.json, cmd.CommandPath())
		}
		return runExternal(cmd, o)
	}}
	cmd.Flags().IntVar(&o.number, "pr", 0, "Original consolidation PR number")
	cmd.Flags().StringVar(&o.head, "head", "", "Expected full prepared commit ID")
	cmd.Flags().BoolVar(&o.withdrawn, "withdrawn", false, "Confirm the exact PR and head have no active queue request")
	cmd.Flags().BoolVar(&o.dry, "dry-run", false, "Preview reuse or replacement without publication")
	cmd.Flags().BoolVarP(&o.yes, "yes", "y", false, "Apply the refresh")
	cmd.Flags().BoolVar(&o.json, "json", false, "Emit one JSON response")
	return cmd
}

func newReconcileCmd(abort bool) *cobra.Command {
	o := externalOptions{abort: abort}
	cmd := &cobra.Command{Use: "finalize", Short: "Reconcile a prepared commit after an external queue lands it", SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			validTarget := o.number > 0 && o.branch == "" || abort && o.branch != "" && !cmd.Flags().Changed("pr")
			if len(args) != 0 || !pr.FullOID(o.head) || !validTarget {
				return externalError(cmd, o.json, errors.New("expected --pr <number> and --head <full prepared commit ID>"))
			}
			return runExternal(cmd, o)
		}}
	if abort {
		cmd.Use = "abort"
		cmd.Short = "Abandon a preparation only after confirming withdrawal from the external queue"
		cmd.Flags().StringVar(&o.branch, "branch", "", "Utility branch instead of --pr if no PR was created")
	}
	cmd.Flags().IntVar(&o.number, "pr", 0, "Consolidation PR number")
	cmd.Flags().StringVar(&o.head, "head", "", "Expected full prepared commit ID")
	cmd.Flags().BoolVarP(&o.yes, "yes", "y", false, "Skip confirmation")
	cmd.Flags().BoolVar(&o.json, "json", false, "Emit one JSON response")
	return cmd
}

func externalError(cmd *cobra.Command, machine bool, err error) error {
	if machine {
		return writeExternal(cmd.OutOrStdout(), action.ExternalResult{}, err)
	}
	return err
}

func writeExternal(out io.Writer, r action.ExternalResult, err error) error {
	if err != nil {
		r.State = "error"
		r.Version = 1
		r.Message = err.Error()
		if r.Code == "" {
			r.Code = "invalid_selection"
		}
	}
	return errors.Join(err, json.NewEncoder(out).Encode(r))
}

func runExternal(cmd *cobra.Command, o externalOptions) error {
	opts := common.GetGlobalOptions(cmd)
	opts.AllowUninitialized = !o.prepare && !o.refresh
	stdout := cmd.OutOrStdout()
	if o.json {
		opts.Interactive = false
		cmd.SetOut(cmd.ErrOrStderr())
		defer cmd.SetOut(stdout)
	}
	if !opts.Interactive && !o.yes && !o.dry && !o.inspect {
		return writePermissionError(stdout, o.json, cmd.CommandPath())
	}
	var result action.ExternalResult
	err := common.RunWithOptions(cmd, opts, func(ctx *app.Context) error {
		e, err := action.NewExternal(ctx.Context, common.MergeDeps(ctx))
		if err != nil {
			return err
		}
		defer func() { result = e.Result }()
		if o.prepare {
			return e.Prepare(ctx.Context, o.branch, o.dry, func(plan *action.Plan) error {
				if o.yes {
					return nil
				}
				ctx.Output.Info("%s", plan.Steps[0].Description)
				for _, b := range plan.BranchesToMerge {
					ctx.Output.Info("  #%d %s", b.PRNumber, b.BranchName)
				}
				return confirmExternal("Publish this consolidation for an external queue?")
			})
		}
		c := action.Candidate{Revision: pr.Revision{Branch: o.branch, SHA: o.head}, PR: git.PRNumber(o.number)}
		if o.refresh {
			return e.Refresh(ctx.Context, c, o.dry, o.withdrawn)
		}
		if o.inspect {
			return e.Inspect(ctx.Context, c)
		}
		return e.Reconcile(ctx.Context, c, o.abort, func(candidate action.Candidate) error {
			if o.yes {
				return nil
			}
			if o.abort {
				return confirmExternal(fmt.Sprintf("Has the queue withdrawn %s? Abort this preparation?", candidate.Branch))
			}
			return confirmExternal(fmt.Sprintf("Reconcile originals for landed PR #%d?", candidate.PR))
		})
	})
	if o.json {
		return writeExternal(stdout, result, err)
	}
	if o.refresh && result.Previous != nil {
		cmd.Printf("Previous #%d %s, action %s\n", result.Previous.PR, result.Previous.SHA, result.Action)
		for i, m := range result.Members {
			if i < len(result.PreviousMembers) {
				cmd.Printf("#%d %s %s -> %s\n", m.PR, m.Branch, result.PreviousMembers[i].SHA, m.SHA)
			}
		}
	}
	if result.Consolidation != nil {
		c := result.Consolidation
		cmd.Printf("Consolidation %s %s %s\n", c.Branch, c.SHA, c.URL)
	}
	for _, w := range result.Warnings {
		cmd.PrintErrln(w)
	}
	if o.inspect && err == nil {
		cmd.Printf("%s %s captured %s current %s, utility head %s, PR %s, queue %s\n", result.Repository, result.Base.Branch, result.Base.SHA, result.TrunkHead, result.UtilityHead, result.PRState, result.Queue)
		for i, m := range result.Members {
			x := result.Results[i]
			cmd.Printf("#%d %s %s remote %s locked=%t %s\n", m.PR, m.Branch, m.SHA, x.RemoteHead, x.Locked, x.Action)
		}
		cmd.Println(result.State)
		if result.Command != "" {
			cmd.Println(result.Command)
		}
		return nil
	}
	for _, m := range result.Results {
		cmd.Printf("#%d %s %s\n", m.PR, m.Action, m.Message)
	}
	if err != nil {
		return err
	}
	if o.dry && !o.refresh {
		cmd.Printf("Would publish a consolidation targeting %s at %s and stop for the external queue.\n", result.Base.Branch, result.Base.SHA)
		for _, m := range result.Members {
			cmd.Printf("#%d %s %s\n", m.PR, m.Branch, m.SHA)
		}
	} else {
		cmd.Println(result.State)
	}
	return nil
}

func writePermissionError(out io.Writer, machine bool, path string) error {
	err := fmt.Errorf("%s requires --yes in non-interactive mode", path)
	if machine {
		return writeExternal(out, action.ExternalResult{Code: "confirmation_required"}, err)
	}
	return err
}

func confirmExternal(question string) error {
	confirmed, err := tui.PromptConfirm(question, false)
	if err != nil {
		return err
	}
	if !confirmed {
		return errors.New("canceled")
	}
	return nil
}
