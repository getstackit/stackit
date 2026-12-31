package worktree

import (
	"encoding/json"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
)

func newArchiveCmd(restore bool) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{Use: "archive <name>", Short: "Compress tracked and untracked files in place, leaving ignored files untouched", Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		return common.Run(cmd, func(ctx *app.Context) error {
			result, err := worktree.Archive(ctx.Context, DepsFrom(ctx), worktree.WorktreeSelector(args[0]), restore)
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
			}
			if restore {
				ctx.Output.Info("Restored %d files in %s", result.Files, args[0])
			} else {
				ctx.Output.Info("Archived %d files in %s · %d bytes compressed to %d", result.Files, args[0], result.OriginalBytes, result.CompressedBytes)
				ctx.Output.Tip("stackit wt restore %s", args[0])
			}
			return nil
		})
	}}
	if restore {
		cmd.Use = "restore <name>"
		cmd.Short = "Restore archived checkout files without overwriting new edits"
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print JSON")
	return cmd
}
