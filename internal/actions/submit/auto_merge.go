package submit

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/workpool"
)

// enableAutoMerge turns on GitHub auto-merge for submitted PRs that target
// trunk. GitHub merges a PR into its own base, so auto-merge on a stacked PR
// would merge it into its parent branch before the parent lands; those PRs get
// it on a later submit, once their parent has landed and they target trunk.
//
// Refusals that leave nothing to repair in the submit (the PR can already
// merge, the repository disallows auto-merge, the PR is in a native GitHub
// Stack) become warnings on the branch. Any other failure fails the submit.
func enableAutoMerge(ctx context.Context, deps Deps, handler Handler, infos []Info, branches []BranchResult) error {
	trunk := deps.Engine.Trunk().Name()
	bases := make(map[string]string, len(infos))
	for _, info := range infos {
		bases[info.BranchName] = info.Base
	}
	var eligible []BranchResult
	for _, b := range branches {
		if b.Status != string(StatusDone) {
			continue
		}
		base := bases[b.Branch]
		if base == "" {
			handler.OnEvent(BranchWarningEvent{BranchName: b.Branch, Warning: "auto-merge not enabled: missing planned PR base"})
			continue
		}
		if base != trunk {
			handler.OnEvent(BranchWarningEvent{
				BranchName: b.Branch,
				Warning:    fmt.Sprintf("auto-merge not enabled: the PR targets %s, not %s; submit with --merge-when-ready again once %s lands", base, trunk, base),
			})
			continue
		}
		eligible = append(eligible, b)
	}
	if len(eligible) == 0 {
		return nil
	}

	client := deps.GitHub()
	method, err := autoMergeMethod(ctx, deps.Config, client)
	if err != nil {
		return fmt.Errorf("PRs submitted, but cannot determine auto-merge method: %w", err)
	}
	return workpool.RunAll(eligible, github.MaxGitHubConcurrency, func(b BranchResult) error {
		if b.PR == nil || *b.PR <= 0 {
			return fmt.Errorf("cannot enable auto-merge for %s: missing PR number", b.Branch)
		}
		remoteCtx, cancel := git.WithRemoteOperationTimeout(ctx)
		defer cancel()
		err := client.EnableAutoMerge(remoteCtx, *b.PR, method, trunk)
		if err == nil {
			return nil
		}
		if warning, ok := autoMergeWarning(*b.PR, err); ok {
			handler.OnEvent(BranchWarningEvent{BranchName: b.Branch, Warning: warning})
			return nil
		}
		return fmt.Errorf("submitted PR #%d (%s), but failed to enable auto-merge: %w", *b.PR, b.Branch, err)
	})
}

// autoMergeWarning describes a refusal that the submit can report and move past.
func autoMergeWarning(pr git.PRNumber, err error) (string, bool) {
	switch {
	case errors.Is(err, github.ErrAutoMergeBaseMismatch):
		return fmt.Sprintf("auto-merge not enabled for PR #%d: %v", pr, err), true
	case errors.Is(err, github.ErrPRUnstableStatus):
		return fmt.Sprintf("auto-merge not enabled for PR #%d. GitHub reports unstable status. Review pending or failed checks before merging", pr), true
	case errors.Is(err, github.ErrPRCleanStatus):
		return fmt.Sprintf("auto-merge not enabled: PR #%d can already merge, and GitHub only sets auto-merge on a PR that is waiting for something", pr), true
	case errors.Is(err, github.ErrAutoMergeNotEnabled):
		return fmt.Sprintf("auto-merge not enabled for PR #%d: the repository does not allow it (Settings → Pull Requests → Allow auto-merge)", pr), true
	case errors.Is(err, github.ErrAutoMergeUnsupportedForStack):
		return fmt.Sprintf("auto-merge not enabled: PR #%d is in a native GitHub Stack, which does not support auto-merge", pr), true
	default:
		return "", false
	}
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
