package worktree

import (
	"context"

	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/actions/hooks"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/output"
)

// ResolveApprovedHooks reads the post-worktree-create hook list from the
// project config in deps.Config and returns the approved subset,
// prompting for any unapproved entries. Must be called from the main thread
// (may prompt interactively).
func ResolveApprovedHooks(deps Deps) ([]string, error) {
	if deps.Config == nil {
		return nil, nil
	}
	projectCfg := deps.Config.ProjectConfig()
	if projectCfg == nil {
		return nil, nil
	}
	return hooks.ResolveApproved(hooks.ResolveRequest{
		Phase:    config.PhasePostWorktreeCreate,
		Commands: projectCfg.Hooks.For(config.PhasePostWorktreeCreate),
		Config:   deps.Config,
		// Default-no so an accidental Enter doesn't approve arbitrary
		// post-worktree-create commands.
		Prompter: handler.ConfirmPromptHandler{Confirmer: deps.Prompts, DefaultYes: false},
		Output:   deps.Out,
	})
}

// RunResolvedHooks executes a pre-resolved list of hooks in the given directory.
// Failures are warned, not blocking — matches the existing worktree behavior.
//
// The caller's context is honored so Ctrl-C interrupts a hook instead of
// waiting out its timeout.
// An empty worktreePath is refused rather than passed through: os/exec treats
// an empty Dir as the current directory, which for these hooks is the user's
// main checkout — the one place they must never run.
func RunResolvedHooks(ctx context.Context, hookCmds []string, worktreePath WorktreePath, out output.Output) {
	if worktreePath == "" {
		if len(hookCmds) > 0 {
			out.Warn("Skipped post-worktree-create hooks: no worktree directory to run them in")
		}
		return
	}
	_ = hooks.Run(ctx, hookCmds, hooks.RunOptions{
		Dir:      worktreePath.String(),
		Blocking: false,
		Output:   out,
	})
}

// RunPostCreateHooks runs any configured post-worktree-create hooks. It reads
// the project config from deps.Config, resolves approvals, and executes approved
// hooks in the worktree directory.
func RunPostCreateHooks(ctx context.Context, deps Deps, worktreePath WorktreePath) {
	approved, err := ResolveApprovedHooks(deps)
	if err != nil {
		deps.Out.Warn("Post-create hooks failed: %v", err)
		return
	}
	RunResolvedHooks(ctx, approved, worktreePath, deps.Out)
}
