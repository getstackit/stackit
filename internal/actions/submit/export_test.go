package submit

import (
	"context"

	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/app/actiondeps"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

// DepsFrom builds submit's collaborators from a test's runtime context. Call
// it after the test has installed its GitHub client, runner and config so the
// action sees them.
func DepsFrom(ctx *app.Context) Deps {
	return Deps{
		Engine:      ctx.Engine,
		Out:         ctx.Output,
		Log:         ctx.Logger,
		GitHub:      ctx.GitHub,
		GitHubError: ctx.GitHubError,
		GHRunner:    ctx.GHRunner,
		PRSync:      actiondeps.PRSync(ctx),
		Restack:     actiondeps.Restack(ctx),
		Snapshots:   actiondeps.Snapshots(ctx),
		Prompts:     ctx.Prompts(),
		Verify:      ctx.Verify,
		Config:      ctx.Config,
	}
}

// PreparePRMetadata prepares PR metadata for a branch. current holds PR content
// prefetched in bulk; a PR missing from it (or a nil map) is fetched directly.
func PreparePRMetadata(ctx context.Context, deps Deps, branch engine.Branch, opts MetadataOptions, current map[git.PRNumber]github.PRContent) (*PRMetadata, error) {
	return preparePRMetadata(ctx, deps, branch, opts, current, deps.Engine.GetScope(branch))
}
