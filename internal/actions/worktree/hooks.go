package worktree

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/actions/hooks"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/worktree/session"
)

type postCreateSetup struct {
	release func() error
}

// WithPostCreateHooks reserves a new managed checkout for one create or attach
// operation. The caller must call RunPostCreateHooks after releasing repository
// ownership to finish setup and clear the reservation.
func (deps Deps) WithPostCreateHooks() Deps {
	deps.postCreateSetup = &postCreateSetup{}
	return deps
}

func postCreateCommands(cfg config.Configurer) []string {
	if cfg != nil {
		if project := cfg.ProjectConfig(); project != nil {
			return project.Hooks.For(config.PhasePostWorktreeCreate)
		}
	}
	return nil
}

func (deps Deps) reservePostCreateSetup(path WorktreePath) error {
	if deps.postCreateSetup == nil || !slices.ContainsFunc(postCreateCommands(deps.Config), func(command string) bool {
		return strings.TrimSpace(command) != ""
	}) {
		return nil
	}
	release, err := session.ReserveSetup(path, config.PhasePostWorktreeCreate)
	if err != nil {
		return fmt.Errorf("record worktree setup: %w", err)
	}
	deps.postCreateSetup.release = release
	return nil
}

func (deps Deps) releasePostCreateSetup() {
	if setup := deps.postCreateSetup; setup != nil && setup.release != nil {
		if err := setup.release(); err != nil {
			deps.Out.Warn("Could not release worktree setup: %v", err)
		}
		setup.release = nil
	}
}

// ResolveApprovedHooks reads the post-worktree-create hook list from the
// project config in deps.Config and returns the approved subset,
// prompting for any unapproved entries. Must be called from the main thread
// (may prompt interactively).
func ResolveApprovedHooks(deps Deps) ([]string, error) {
	return hooks.ResolveApproved(hooks.ResolveRequest{
		Phase:    config.PhasePostWorktreeCreate,
		Commands: postCreateCommands(deps.Config),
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
	defer deps.releasePostCreateSetup()
	approved, err := ResolveApprovedHooks(deps)
	if err != nil {
		deps.Out.Warn("Post-create hooks failed: %v", err)
		return
	}
	RunResolvedHooks(ctx, approved, worktreePath, deps.Out)
}
