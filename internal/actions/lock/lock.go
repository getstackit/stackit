// Package lock provides functionality for locking and unlocking branches in a stack.
package lock

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/submit"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
)

// Engine lists exactly the engine methods lock and unlock call.
type Engine interface {
	engine.BranchLookup
	Graph(ctx context.Context, strategy engine.SortStrategy) *engine.StackGraph
	ReadBranchRemoteStatuses(ctx context.Context, branches engine.Branches) engine.BranchRemoteStatuses
	SetLocked(ctx context.Context, branches engine.Branches, reason engine.LockReason) (engine.BatchLockResult, error)
}

// Deps are the collaborators lock and unlock need. Adapters build them from
// their own runtime state; the action never sees bootstrap types.
type Deps struct {
	Engine Engine
	Out    output.Output
	// PRSync pushes the lock metadata and refreshes the affected PRs.
	PRSync actions.PRSync
	// Submit runs the nested submit offered before locking unpushed branches.
	Submit submit.Deps
}

// Handler supplies interactive prompts and progress for the optional nested submit.
type Handler interface {
	PromptSubmitBeforeLock() (bool, error)
	PromptUnlockDownstack([]string) (bool, error)
	SubmitHandler() submit.Handler
}

// Action locks the specified branch and its downstack.
func Action(ctx context.Context, deps Deps, branchName string, handler Handler) error {
	return setLock(ctx, deps, branchName, handler, engine.LockReasonUser)
}

// Unlock unlocks the specified branch and its upstack.
func Unlock(ctx context.Context, deps Deps, branchName string, handler Handler) error {
	return setLock(ctx, deps, branchName, handler, engine.LockReasonNone)
}

func setLock(ctx context.Context, deps Deps, branchName string, h Handler, reason engine.LockReason) error {
	eng, out := deps.Engine, deps.Out
	branch := eng.GetBranch(branchName)
	if reason.IsLocked() && branch.IsTrunk() {
		return fmt.Errorf("cannot lock trunk branch %s", branchName)
	}
	if !branch.IsTracked() {
		return fmt.Errorf("branch %s is not tracked by stackit", branchName)
	}

	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	var branches engine.Branches
	verb, state, done := "lock", "locked", "Locked"
	if reason.IsLocked() {
		branches = graph.Downstack(branch, engine.IncludeCurrentBranch)
		if h != nil {
			if err := offerSubmit(ctx, deps, branchName, h, branches); err != nil {
				return err
			}
		}
	} else {
		verb, state, done = "unlock", "unlocked", "Unlocked"
		branches = graph.Upstack(branch, engine.IncludeCurrentBranch)
		if h != nil {
			locked := graph.Downstack(branch, engine.ExcludeCurrentBranch).WithoutTrunk().Filter(engine.Branch.IsLocked)
			if len(locked) > 0 {
				if yes, err := h.PromptUnlockDownstack(locked.Names()); err == nil && yes {
					branches = branches.Concat(locked)
				}
			}
		}
	}

	changes := branches.WithoutTrunk().Filter(func(b engine.Branch) bool {
		if b.IsLocked() != reason.IsLocked() {
			return true
		}
		out.Info("Branch %s is already %s.", output.Branch(b.Name(), b.Name() == branchName), state)
		return false
	})
	if len(changes) == 0 {
		return nil
	}
	res, err := eng.SetLocked(ctx, changes, reason)
	if err != nil {
		for name, branchErr := range res.Errors {
			out.Warn("Failed to %s %s: %v", verb, name, branchErr)
		}
		return fmt.Errorf("failed to %s branches: %w", verb, err)
	}
	for _, name := range res.AffectedBranches {
		out.Info("%s %s.", done, output.Branch(name, name == branchName))
	}

	// Locks are shared state. Push metadata and refresh PRs immediately so
	// collaborators see the change and CI reruns without waiting for sync.
	if err := deps.PRSync.PushAndSync(ctx, res.AffectedBranches); err != nil {
		out.Debug("Failed to push metadata changes: %v", err)
	}
	return nil
}

func offerSubmit(ctx context.Context, deps Deps, branchName string, handler Handler, branches engine.Branches) error {
	eng, out := deps.Engine, deps.Out
	// Check for unpushed commits
	unpushedBranches := []string{}
	remoteCtx, cancelRemote := git.WithRemoteOperationTimeout(ctx)
	remoteStatuses := eng.ReadBranchRemoteStatuses(remoteCtx, branches)
	cancelRemote()
	for _, b := range branches.WithoutTrunk() {
		status := remoteStatuses[b.Name()]
		if !status.Matches() && (status.Ahead() || status.MissingRemote() || status.Diverged()) {
			unpushedBranches = append(unpushedBranches, b.Name())
		}
	}

	if len(unpushedBranches) == 0 {
		return nil
	}
	out.Warn("The following branches have unpushed commits:")
	for _, b := range unpushedBranches {
		out.Warn("  - %s", b)
	}
	// A canceled submit prompt skips submission and still locks the branches.
	if confirm, err := handler.PromptSubmitBeforeLock(); err == nil && confirm {
		opts := submit.Options{Branch: branchName, StackRange: engine.StackRangeDownstack(engine.IncludeCurrentBranch)}
		if err := submit.Action(ctx, deps.Submit, opts, handler.SubmitHandler()); err != nil {
			return fmt.Errorf("failed to submit before locking: %w", err)
		}
	}
	return nil
}
