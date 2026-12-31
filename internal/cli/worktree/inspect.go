package worktree

import (
	"encoding/json"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/worktree/session"
)

func newInspectCmd(handoff bool) *cobra.Command {
	var asJSON, conflicts bool
	var file string
	cmd := &cobra.Command{Use: "inspect <name>", Short: "Show session history, stack commits, local edits and recovery steps", Args: cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return common.Run(cmd, func(ctx *app.Context) error {
				i, err := worktree.Inspect(ctx.Context, DepsFrom(ctx), worktree.WorktreeSelector(args[0]), conflicts)
				if err != nil {
					return err
				}
				if file != "" {
					note, err := common.ReadMessage("", file)
					if err != nil {
						return err
					}
					if err := session.WriteNote(i.Worktree.Path, note); err != nil {
						return err
					}
					i.Note = note
				}
				if asJSON {
					return json.NewEncoder(cmd.OutOrStdout()).Encode(i)
				}
				renderWorktreeEntry(ctx, i.Worktree, "", "")
				if s := i.Worktree.Session; s != nil {
					ctx.Output.Info("  Session %s · %s", s.ID, s.StartRevision)
					if s.Task != "" {
						ctx.Output.Info("  Task %q", s.Task)
					}
				}
				for _, b := range i.Branches {
					ctx.Output.Info("  %s (%d commits)", b.Name, len(b.Commits))
					for _, commit := range b.Commits {
						ctx.Output.Info("    %q", commit)
					}
				}
				for _, group := range []struct {
					label string
					paths []string
				}{{"Since start", i.Changed}, {"Staged", i.Staged}, {"Unstaged", i.Unstaged}, {"Untracked", i.Untracked}, {"Unmerged", i.Unmerged}} {
					for _, name := range group.paths {
						ctx.Output.Info("  %-14s %q", group.label, name)
					}
				}
				if i.Operation != "" {
					ctx.Output.Info("  In progress: %s", i.Operation)
				}
				if i.Note != "" {
					ctx.Output.Info("  Note: %q", i.Note)
				}
				if i.Conflicts != nil {
					i.Conflicts.Print(ctx.Output)
				}
				for _, step := range i.Next {
					ctx.Output.Tip("%s", step)
				}
				return nil
			})
		}}
	if handoff {
		cmd.Use = "handoff <name>"
		cmd.Short = "Read a worktree report or leave a local handoff note"
		cmd.Flags().StringVarP(&file, "file", "F", "", "Save a note from a file or - for stdin")
	}
	cmd.Flags().BoolVar(&conflicts, "conflicts", false, "Include cross-worktree conflict analysis")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print JSON")
	return cmd
}
