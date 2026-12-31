package common

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/impact"
	"github.com/getstackit/stackit/internal/app"
)

func AddPreviewFlags(cmd *cobra.Command, dryRun *bool) {
	cmd.Flags().BoolVar(dryRun, "dry-run", false, "Preview the edit and its effect on descendants without applying it")
	cmd.Flags().Bool("json", false, "Print the preview as JSON (requires --dry-run)")
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		if asJSON && !*dryRun {
			return errors.New("--json requires --dry-run")
		}
		return nil
	}
}

func Preview(cmd *cobra.Command, ctx *app.Context, req impact.Request) error {
	report, err := impact.Plan(ctx.Context, ctx.Engine, req)
	if err != nil {
		return err
	}
	asJSON, _ := cmd.Flags().GetBool("json")
	if asJSON {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(report)
	}
	ctx.Output.Info("%s %s · %d branches, %d open PRs, %d dependent worktrees (%d active)", report.Operation, report.Target, len(report.Branches), report.OpenPRs, len(report.Worktrees), report.Active)
	if req.Operation != "impact" {
		ctx.Output.Info("Predicted conflicts: %d", report.Conflicts)
	}
	for _, e := range report.Branches {
		detail := e.Reason
		if len(e.Files) > 0 {
			detail = fmt.Sprintf("%q", e.Files)
		}
		if e.Parent != "" {
			detail += " on " + e.Parent
		}
		if e.Worktree != "" {
			detail += " (later in " + e.Worktree + ")"
		}
		ctx.Output.Info("  %-24s %-10s %-10s %s", e.Branch, e.Action, e.Status, strings.TrimSpace(detail))
	}
	for _, w := range report.Worktrees {
		status := ""
		if w.Session != nil {
			status = fmt.Sprintf(" · %q %s", w.Session.Tool, w.Session.State)
		}
		ctx.Output.Info("  %s depends on %s%s", w.Name, w.From, status)
	}
	ctx.Output.Info("No changes applied.")
	return nil
}
