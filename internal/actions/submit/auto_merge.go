package submit

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/workpool"
)

func enableAutoMerge(ctx context.Context, deps Deps, branches []BranchResult) error {
	client := deps.GitHub()
	method, err := autoMergeMethod(ctx, deps.Config, client)
	if err != nil {
		return fmt.Errorf("PRs submitted, but cannot determine auto-merge method: %w", err)
	}
	return workpool.RunAll(branches, github.MaxGitHubConcurrency, func(b BranchResult) error {
		if b.Status != string(StatusDone) {
			return nil
		}
		if b.PR == nil || *b.PR <= 0 {
			return fmt.Errorf("cannot enable auto-merge for %s: missing PR number", b.Branch)
		}
		remoteCtx, cancel := git.WithRemoteOperationTimeout(ctx)
		defer cancel()
		if err := client.EnableAutoMerge(remoteCtx, *b.PR, method); err != nil {
			return fmt.Errorf("submitted PR #%d (%s), but failed to enable auto-merge: %w", *b.PR, b.Branch, err)
		}
		return nil
	})
}

// Follow merge's non-interactive preference order without prompting inside
// the submit progress UI or changing the user's saved preference.
func autoMergeMethod(ctx context.Context, cfg Config, client github.PRMerger) (github.MergeMethod, error) {
	if cfg != nil {
		if method := cfg.MergeMethod(); method != "" {
			return method, nil
		}
	}
	settings, err := client.GetAllowedMergeMethods(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case settings.AllowSquashMerge:
		return github.MergeMethodSquash, nil
	case settings.AllowMergeCommit:
		return github.MergeMethodMerge, nil
	case settings.AllowRebaseMerge:
		return github.MergeMethodRebase, nil
	default:
		return "", errors.New("no merge methods are allowed for this repository")
	}
}
