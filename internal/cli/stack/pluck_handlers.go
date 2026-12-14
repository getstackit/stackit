package stack

import (
	"github.com/getstackit/stackit/internal/actions/pluck"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui"
	"github.com/getstackit/stackit/internal/tui/style"
)

func promptConfirmPluck(out output.Output, preview pluck.Preview) (bool, error) {
	out.Newline()
	out.Info("Pluck Preview:")
	out.Info("  Branch: %s", style.ColorCurrentBranch(preview.SourceBranch))
	out.Info("  From:   %s", style.ColorBranchName(preview.OldParent))
	out.Info("  To:     %s", style.ColorBranchName(preview.NewParent))

	if len(preview.Commits) > 0 {
		out.Newline()
		out.Info("Commits to be moved (%d):", len(preview.Commits))
		for _, commit := range preview.Commits {
			out.Info("  • %s", commit)
		}
	}

	if len(preview.Children) > 0 {
		out.Newline()
		out.Info("Children to be reparented to %s (%d):",
			style.ColorBranchName(preview.ChildNewParent),
			len(preview.Children))
		for _, child := range preview.Children {
			out.Info("  • %s", style.ColorBranchName(child))
		}
	}

	out.Newline()
	out.Info("This will:")
	if len(preview.Children) > 0 {
		out.Info("  1. Reparent %d children to %s",
			len(preview.Children),
			style.ColorBranchName(preview.ChildNewParent))
		out.Info("  2. Move %s to %s",
			style.ColorCurrentBranch(preview.SourceBranch),
			style.ColorBranchName(preview.NewParent))
	} else {
		out.Info("  1. Move %s to %s",
			style.ColorCurrentBranch(preview.SourceBranch),
			style.ColorBranchName(preview.NewParent))
	}
	out.Newline()

	return tui.PromptConfirm("Proceed with pluck?", true)
}
