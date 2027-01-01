// Package common provides shared helper functions for CLI commands.
package common

import (
	"fmt"
	"sync"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/tui/style"
	"github.com/getstackit/stackit/internal/worktree/archive"
)

// GetGlobalOptions returns runtime.GlobalOptions populated from a cobra.Command's flags
func GetGlobalOptions(cmd *cobra.Command) app.GlobalOptions {
	interactive, _ := cmd.Flags().GetBool("interactive")
	verify, _ := cmd.Flags().GetBool("verify")
	debug, _ := cmd.Flags().GetBool("debug")
	quiet, _ := cmd.Flags().GetBool("quiet")
	cwd, _ := cmd.Flags().GetString("cwd")

	return app.GlobalOptions{
		Interactive: interactive,
		Verify:      verify,
		Debug:       debug,
		Quiet:       quiet,
		Cwd:         cwd,
	}
}

// Run is a helper that provides a runtime context to a command's execution function
func Run(cmd *cobra.Command, fn func(ctx *app.Context) error) error {
	opts := GetGlobalOptions(cmd)
	return RunWithOptions(cmd, opts, fn)
}

// RunWithOptions is like Run but allows commands to tune context construction.
func RunWithOptions(cmd *cobra.Command, opts app.GlobalOptions, fn func(ctx *app.Context) error) error {
	return runWithPostAction(cmd, opts, func(ctx *app.Context) (func(), error) {
		return nil, fn(ctx)
	})
}

// RunWithPostAction allows an action to return work that runs after its
// repository reservation has been released, before the command's post-hooks.
func RunWithPostAction(cmd *cobra.Command, fn func(ctx *app.Context) (func(), error)) error {
	return runWithPostAction(cmd, GetGlobalOptions(cmd), fn)
}

func runWithPostAction(cmd *cobra.Command, opts app.GlobalOptions, fn func(ctx *app.Context) (func(), error)) error {
	var onWait func()
	if asJSON, _ := cmd.Flags().GetBool("json"); !opts.Quiet && !asJSON {
		onWait = sync.OnceFunc(func() {
			cmd.PrintErrln("Waiting for another Stackit command to release the worktree ownership lock...")
		})
	}
	lock := func() (func(), error) {
		return guardOwnership(cmd.Context(), commandPath(cmd), opts.Cwd, onWait)
	}
	release, err := lock()
	if err != nil {
		return err
	}
	unlock := func() {
		if release != nil {
			release()
			release = nil
		}
	}
	defer unlock()

	ctx, err := newCommandContext(cmd, opts)
	if err != nil {
		return err
	}
	held := release != nil
	if err := runCommandHooks(ctx, cmd, PhasePre, unlock); err != nil {
		return HandleCommandError(err)
	}
	if held && release == nil {
		// A pre-hook may run a Stackit command and change the checkout or
		// ownership graph. Acquire the lock again before reading either.
		release, err = lock()
		if err != nil {
			return err
		}
		ctx, err = newCommandContext(cmd, opts)
		if err != nil {
			return err
		}
	}

	actionCtx := ctx.Context
	if release != nil {
		ctx.Context = git.WithCommandEnv(actionCtx, gitHookNoWaitEnv+"=1")
	}
	after, err := fn(ctx)
	ctx.Context = actionCtx
	unlock()
	if after != nil {
		after()
	}
	// Post-hooks fire regardless of fn outcome so users can observe success
	// and failure both. Their errors are surfaced as warnings (non-blocking).
	_ = runCommandHooks(ctx, cmd, PhasePost, nil)
	if err != nil {
		// The conflict workflow already printed full resolution instructions;
		// silence cobra's "Error: ..." reprint but keep the non-zero exit.
		if errors.Is(err, errors.ErrConflictWorkflow) {
			cmd.SilenceErrors = true
		}
		return HandleCommandError(err)
	}
	return nil
}

func newCommandContext(cmd *cobra.Command, opts app.GlobalOptions) (*app.Context, error) {
	ctx, err := app.GetContextWithWriter(cmd.Context(), opts, cmd.OutOrStdout())
	if err != nil {
		return nil, err
	}
	if ctx.RepoRoot != "" && archive.Exists(git.WorktreePath(ctx.RepoRoot)) {
		return nil, fmt.Errorf("checkout is archived, run stackit wt restore from another checkout")
	}
	ctx.Prompter = TUIPrompter{}

	// Populate worktree context
	if ctx.Engine != nil && !opts.SkipManagedWorktreeCheck {
		if isManaged, wtInfo, err := ctx.Engine.IsInManagedWorktree(ctx.Context); err == nil && isManaged {
			ctx.InManagedWorktree = true
			ctx.WorktreeInfo = wtInfo
		}
	}

	return ctx, nil
}

// ApplyReadOnlyCurrentBranch tunes opts for commands that only inspect the
// current branch or its parent chain: skip the full metadata bootstrap and
// the managed-worktree check. Compose this when the optimization only applies
// to some code paths (e.g. show vs. write modes of a single command).
func ApplyReadOnlyCurrentBranch(opts app.GlobalOptions) app.GlobalOptions {
	opts.EngineLoadMode = new(engine.LoadModeBranchesOnly)
	opts.SkipManagedWorktreeCheck = true
	return opts
}

// RunReadOnlyCurrentBranch is for commands whose every code path is a
// read-only inspection of the current branch or its parent chain.
func RunReadOnlyCurrentBranch(cmd *cobra.Command, fn func(ctx *app.Context) error) error {
	return RunWithOptions(cmd, ApplyReadOnlyCurrentBranch(GetGlobalOptions(cmd)), fn)
}

// ResolveBranchArg returns the first positional branch argument, or the current
// branch name when no argument was provided.
func ResolveBranchArg(ctx *app.Context, args []string, missingErr error) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}

	currentBranch := ctx.Engine.CurrentBranch(ctx.Context)
	if currentBranch == nil {
		return "", missingErr
	}
	return currentBranch.Name(), nil
}

// HandleCommandError formats known error types for user display.
func HandleCommandError(err error) error {
	if errors.Is(err, errors.ErrCanceled) {
		return nil
	}
	if modErr, ok := errors.AsType[*errors.BranchModificationError](err); ok {
		return &displayError{msg: style.FormatBranchModificationError(modErr), err: err}
	}
	return err
}

// displayError replaces an error's message with a user-facing rendering while
// keeping the original in the chain, so errors.Is/As still see it.
type displayError struct {
	msg string
	err error
}

func (e *displayError) Error() string { return e.msg }
func (e *displayError) Unwrap() error { return e.err }

// CompleteBranches is a helper for cobra.ValidArgsFunction and RegisterFlagCompletionFunc
// that returns all branch names in the repository.
func CompleteBranches(cmd *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	cwd, _ := cmd.Flags().GetString("cwd")
	runner := git.NewRunner(nil)
	if cwd != "" {
		runner = git.NewRunnerWithPath(cwd, nil)
	}
	branches, err := runner.GetAllBranchNames(cmd.Context())
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	return branches, cobra.ShellCompDirectiveNoFileComp
}
