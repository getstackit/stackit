package branch

import (
	"fmt"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/tui"
	"github.com/getstackit/stackit/internal/tui/style"
)

func stagingOptions(tracked, untracked int, allowEmpty bool) []tui.SelectOption {
	total := tracked + untracked
	options := []tui.SelectOption{{Label: fmt.Sprintf("Stage all %d %s", total, actions.Pluralize("file", total)), Value: "stage-all"}}
	if tracked > 0 {
		if untracked > 0 {
			options = append(options, tui.SelectOption{Label: "Stage tracked files only", Value: "tracked"})
		}
		options = append(options, tui.SelectOption{Label: "Choose hunks in tracked files", Value: "patch"})
	}
	if allowEmpty {
		options = append(options, tui.SelectOption{Label: "Create an empty branch", Value: "empty"})
	}
	return append(options, tui.SelectOption{Label: "Cancel", Value: "cancel"})
}

func promptStaging(tracked, untracked int, allowEmpty bool) (git.StagingOptions, error) {
	title := fmt.Sprintf("Nothing staged · %d tracked %s · %d untracked", tracked, actions.Pluralize("change", tracked), untracked)
	choice, err := tui.PromptSelect(title, stagingOptions(tracked, untracked, allowEmpty), 0)
	if err != nil {
		return git.StagingOptions{}, err
	}
	switch choice {
	case "stage-all":
		return git.StagingOptions{All: true}, nil
	case "tracked":
		return git.StagingOptions{Update: true}, nil
	case "patch":
		return git.StagingOptions{Patch: true}, nil
	case "empty":
		return git.StagingOptions{}, nil
	default:
		return git.StagingOptions{}, errors.ErrCanceled
	}
}

// Report the whole branch diff, including earlier commits on an amended branch.
func showBranchStats(ctx *app.Context, name string) {
	branch := ctx.Engine.GetBranch(name)
	if !branch.IsTracked() {
		return
	}
	stat := ctx.Engine.BatchDiffStats(ctx.Context, engine.Branches{branch})[name]
	if stat.FilesChanged > 0 {
		ctx.Output.Info("  Branch diff · %d %s · %s %s", stat.FilesChanged, actions.Pluralize("file", stat.FilesChanged), style.ColorGreen(fmt.Sprintf("+%d", stat.Added)), style.ColorRed(fmt.Sprintf("−%d", stat.Deleted)))
	}
}
