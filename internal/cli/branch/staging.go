package branch

import (
	"fmt"
	"strconv"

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
	if total > 1 {
		options = append(options, tui.SelectOption{Label: "Choose files", Value: "files"})
	}
	if allowEmpty {
		options = append(options, tui.SelectOption{Label: "Create an empty branch", Value: "empty"})
	}
	return append(options, tui.SelectOption{Label: "Cancel", Value: "cancel"})
}

func promptStaging(ctx *app.Context, target string, tracked, untracked int, allowEmpty bool) (git.StagingOptions, error) {
	title := target + fmt.Sprintf("\nNothing staged · %d tracked %s · %d untracked", tracked, actions.Pluralize("change", tracked), untracked)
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
	case "files":
		changed, added, err := git.StagingPaths(ctx.Context, git.NewRunnerWithPath(ctx.RepoRoot, ctx.Logger))
		if err != nil {
			return git.StagingOptions{}, err
		}
		return chooseFiles(target, changed, added, tui.PromptMultiSelect)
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
		ctx.Output.Info("  Branch diff · %s", formatDiffStats(stat.FilesChanged, stat.Added, stat.Deleted))
	}
}

func chooseFiles(title string, tracked, untracked []string, prompt func(string, []string) ([]string, error)) (git.StagingOptions, error) {
	paths := make(map[string]string)
	var labels []string
	add := func(prefix string, files []string) {
		for _, path := range files {
			quoted := strconv.Quote(path)
			label := prefix + quoted[1:len(quoted)-1]
			paths[label] = path
			labels = append(labels, label)
		}
	}
	add("tracked  ", tracked)
	add("new      ", untracked)
	selected, err := prompt(title, labels)
	if err != nil {
		return git.StagingOptions{}, err
	}
	if len(selected) == 0 {
		return git.StagingOptions{}, errors.ErrCanceled
	}
	var opts git.StagingOptions
	for _, label := range selected {
		opts.Paths = append(opts.Paths, paths[label])
	}
	return opts, nil
}

func formatDiffStats(files, added, deleted int) string {
	return fmt.Sprintf("%d %s · %s %s", files, actions.Pluralize("file", files), style.ColorGreen(fmt.Sprintf("+%d", added)), style.ColorRed(fmt.Sprintf("−%d", deleted)))
}
