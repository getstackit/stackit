package actions

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/git"
)

// StagingPrompt chooses what to put in an empty index before taking the undo snapshot.
type StagingPrompt func(tracked, untracked int) (git.StagingOptions, error)

// ChooseStaging counts individual untracked files only when presenting a choice.
// Normal porcelain status folds an entire new directory into a single entry.
func ChooseStaging(ctx context.Context, status git.WorktreeStatus, list func(context.Context) ([]string, error), prompt StagingPrompt) (git.StagingOptions, error) {
	n := 0
	if status.Untracked {
		files, err := list(ctx)
		if err != nil {
			return git.StagingOptions{}, fmt.Errorf("count untracked files: %w", err)
		}
		n = len(files)
	}
	return prompt(status.UnstagedCount, n)
}
