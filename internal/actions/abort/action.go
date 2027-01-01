package abort

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
)

// Options contains options for the abort command
type Options struct {
	Force bool
}

// Engine lists exactly the engine methods abort calls.
type Engine interface {
	actions.RecoveryEngine
	actions.TopologyEngine
	engine.BranchLookup
	CurrentBranchName(ctx context.Context) string
	ReattachAfterAbort(ctx context.Context, branch string) error
	PrepareAbort(ctx context.Context, snapshot *engine.Snapshot, moves git.RestackMoves, branchTips map[string]string) (restore func(context.Context) error, tips map[string]string, err error)
	LoadSnapshot(snapshotID string) (*engine.Snapshot, error)
}

// Deps are the collaborators abort needs.
type Deps struct {
	Engine   Engine
	Out      output.Output
	RepoRoot string
	// LinearStacks reflects stack.shape=linear, for the restored-topology warning.
	LinearStacks bool
}

// Action cancels an in-progress operation
func Action(ctx context.Context, deps Deps, opts Options, prompt handler.Confirmer) error {
	ctx = git.WithoutSubmoduleRecursion(ctx)
	eng := deps.Engine
	out := deps.Out

	rebaseInProgress := eng.IsRebaseInProgress(ctx)
	mergeInProgress := eng.IsMergeInProgress(ctx)
	gitActive := rebaseInProgress || mergeInProgress

	// Check for continuation state. It also names the snapshot the halted
	// command recorded, which is the only one abort may roll back to.
	continuation, continuationErr := config.GetContinuationState(deps.RepoRoot)
	hasContinuation := continuationErr == nil

	if hasContinuation && !ContinuationOwnsAbort(ctx, eng, continuation) {
		if err := config.ClearContinuationState(deps.RepoRoot); err != nil {
			out.Debug("Failed to clear stale continuation state: %v", err)
		}
		out.Info("No operation in progress to abort. Cleared leftover state from a conflict finished outside stackit.")
		out.Info("Use %s to roll back to an earlier state.", output.Cyan("stackit undo"))
		return nil
	}

	if !rebaseInProgress && !mergeInProgress && !hasContinuation {
		out.Info("No operation in progress to abort.")
		return nil
	}

	// Confirm unless force is used
	if !opts.Force {
		if prompt == nil {
			out.Info("Use --force flag to abort without confirmation in non-interactive mode.")
			out.Info("Abort canceled.")
			return nil
		}
		confirmed, err := prompt.Confirm("Are you sure you want to abort the current operation? This will roll back the repository to its previous state.", false)
		if err != nil {
			return fmt.Errorf("failed to get confirmation: %w", err)
		}
		if !confirmed {
			out.Info("Abort canceled.")
			return nil
		}
	}

	// A refusal must leave both Git's conflict and the continuation intact.
	var snapshot *engine.Snapshot
	var restore func(context.Context) error
	newLease := false
	if hasContinuation && continuation.SnapshotID != "" {
		// An expired snapshot is reported after unwinding Git, as before.
		saved, err := eng.LoadSnapshot(continuation.SnapshotID)
		switch {
		case err != nil && !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("cannot read the rollback point before abort: %w", err)
		case err == nil:
			snapshot = saved
			newLease = continuation.AbortRollback == nil
			if newLease {
				continuation.AbortRollback = &config.AbortRollback{}
				if !gitActive && continuation.RollbackPending {
					// A pending abort from an older version has no record
					// of which commits it may safely replace.
					continuation.AbortRollback.BranchTips = map[string]string{}
				}
			}
			if !gitActive && (!newLease || continuation.AbortRollback.BranchTips != nil) {
				if err := checkDetachedRollbackHead(ctx, eng, continuation); err != nil {
					return err
				}
			}
			restore, continuation.AbortRollback.BranchTips, err = eng.PrepareAbort(ctx, snapshot, continuation.RestackMoves, continuation.AbortRollback.BranchTips)
			if err != nil {
				if rebaseInProgress {
					return fmt.Errorf("rebase left in progress: %w. Resolve the conflict and run 'stackit continue' to keep the restack", err)
				}
				return fmt.Errorf("cannot abort safely: %w", err)
			}
		}
	}

	// A manual Git abort leaves only the continuation. Refuse new edits
	// before marking rollback pending, so the usual stale-state checks
	// still apply if the user later moves on to a different commit.
	if snapshot != nil && !gitActive {
		if newLease {
			if err := recordRollbackHead(ctx, eng, continuation); err != nil {
				return err
			}
		}
		if err := actions.CheckRestoreWorktree(ctx, eng, deps.RepoRoot, "abort"); err != nil {
			if newLease {
				err = errors.Join(err, config.PersistContinuationState(deps.RepoRoot, continuation))
			}
			return err
		}
	}

	// Mark the rollback as begun before unwinding Git's operation, so a retry
	// after a failed restore is still recognized as this abort.
	if hasContinuation && (!continuation.RollbackPending || newLease) {
		continuation.RollbackPending = true
		if err := config.PersistContinuationState(deps.RepoRoot, continuation); err != nil {
			return fmt.Errorf("failed to record abort in progress: %w", err)
		}
	}

	// Abort Git operations
	if rebaseInProgress {
		out.Info("Aborting rebase...")
		if err := eng.RebaseAbort(ctx); err != nil {
			return fmt.Errorf("failed to abort rebase: %w", err)
		}
	}
	if mergeInProgress {
		out.Info("Aborting merge...")
		if err := eng.MergeAbort(ctx); err != nil {
			return fmt.Errorf("failed to abort merge: %w", err)
		}
	}

	ctx = context.WithoutCancel(ctx)
	if snapshot != nil && gitActive {
		if err := recordRollbackHead(ctx, eng, continuation); err != nil {
			return err
		}
		if err := config.PersistContinuationState(deps.RepoRoot, continuation); err != nil {
			return fmt.Errorf("failed to record checkout after Git abort: %w", err)
		}
		if err := actions.CheckRestoreWorktree(ctx, eng, deps.RepoRoot, "abort"); err != nil {
			return errors.Join(err, eng.ReattachAfterAbort(ctx, snapshot.CurrentBranch))
		}
	}

	// Keep the rollback binding until restoration succeeds. In particular,
	// an untracked-file collision can be resolved and the abort retried even
	// though Git's rebase has already been unwound.
	if err := restoreBoundSnapshot(ctx, deps, continuation, snapshot, restore); err != nil {
		return err
	}

	// Clear continuation state
	if hasContinuation {
		if err := config.ClearContinuationState(deps.RepoRoot); err != nil {
			out.Debug("Failed to clear continuation state: %v", err)
		}
	}

	return nil
}

func recordRollbackHead(ctx context.Context, eng Engine, continuation *config.ContinuationState) error {
	revision, err := eng.GetBranch("HEAD").Revision(ctx)
	if err != nil {
		return fmt.Errorf("could not record the checkout tip for abort: %w", err)
	}
	continuation.AbortRollback.Head = revision
	return nil
}

func checkDetachedRollbackHead(ctx context.Context, eng Engine, continuation *config.ContinuationState) error {
	if eng.CurrentBranchName(ctx) != "" {
		return nil
	}
	revision, err := eng.GetBranch("HEAD").Revision(ctx)
	if err != nil {
		return fmt.Errorf("could not verify detached HEAD before abort: %w", err)
	}
	expected := continuation.AbortRollback.Head
	if expected == "" {
		// If Git unwound but Stackit could not record HEAD, the rebase's
		// original tip is the only detached checkout we can identify.
		expected = continuation.ExpectedBranchRevision
	}
	if revision != expected {
		return errors.New("detached HEAD changed since abort began. Keep the commit on a branch before leaving detached HEAD")
	}
	return nil
}

// ContinuationOwnsAbort reports whether abort should unwind this continuation,
// rather than treat it as stale or leave abort to another interrupted
// operation such as a failed absorb.
//
// A live rebase or merge always belongs to it. Once Git's operation is gone,
// the continuation still belongs to abort if an earlier abort began the
// rollback, or if the rebased branch still sits at its pre-rebase tip: the
// user unwound Git by hand (`git rebase --abort`) and the rollback is still
// owed. A branch that has moved on means the conflict was finished outside
// stackit (`git rebase --continue`); its snapshot predates whatever the user
// has done since, and restoring it would roll that work back.
func ContinuationOwnsAbort(ctx context.Context, eng Engine, continuation *config.ContinuationState) bool {
	if eng.IsRebaseInProgress(ctx) || eng.IsMergeInProgress(ctx) || continuation.RollbackPending {
		return true
	}
	if continuation.CurrentBranchOverride == "" || continuation.ExpectedBranchRevision == "" {
		return false
	}
	revision, err := eng.GetBranch(continuation.CurrentBranchOverride).Revision(ctx)
	return err == nil && revision == continuation.ExpectedBranchRevision
}

// restoreBoundSnapshot rolls back to the snapshot the halted command recorded,
// and to no other.
//
// Abort used to restore whichever snapshot was newest on disk, on the
// assumption that it belonged to the halted command. For a command that took
// no snapshot — reorder, delete, submit and sync all used to — that assumption
// picked up some earlier command's snapshot instead: aborting a conflicted
// reorder would roll the repository back past a `create` and delete the branch
// that create had made. Restoring nothing is the only safe answer when the
// halted command left no rollback point.
func restoreBoundSnapshot(ctx context.Context, deps Deps, continuation *config.ContinuationState, snapshot *engine.Snapshot, restore func(context.Context) error) error {
	eng := deps.Engine
	out := deps.Out

	if continuation == nil || continuation.SnapshotID == "" {
		out.Info("Operation aborted. It recorded no rollback point, so branches are as it left them.")
		out.Info("Use %s to roll back to an earlier state.", output.Cyan("stackit undo"))
		return nil
	}

	if snapshot == nil {
		// The snapshot aged out of the undo stack (undo.depth) or was removed
		// by hand. Guessing at a different one is what this function exists to
		// prevent.
		out.Warn("The rollback point recorded for this operation is no longer available.")
		out.Info("Operation aborted; branches are as it left them. Use %s to roll back to an earlier state.", output.Cyan("stackit undo"))
		return nil
	}

	out.Info("Restoring to state before %s started...", output.Cyan("stackit "+snapshot.Command))
	if err := restore(ctx); err != nil {
		return fmt.Errorf("failed to restore snapshot: %w", err)
	}
	restoreUncommittedWork(ctx, eng, out, continuation.SnapshotID, snapshot.Command)
	actions.WarnIfNonLinearRestore(ctx, eng, out, deps.LinearStacks, "Abort")
	out.Info("Successfully aborted and restored repository state.")

	return nil
}

// restoreUncommittedWork hands back the uncommitted changes the halted command
// consumed. Restoring refs alone is not "where I started": modify amends the
// working tree into a commit before it restacks, so rolling that commit away
// without replacing the changes deletes work the user never committed
// themselves, leaving it reachable through nothing but the reflog.
//
// Best effort by design. The rollback has already succeeded at this point, and
// failing the whole abort over the working tree would strand the user mid-
// conflict; the failure names the ref the capture is anchored under instead, so
// the work is still reachable.
func restoreUncommittedWork(ctx context.Context, eng actions.RecoveryEngine, out output.Output, snapshotID, command string) {
	restored, err := eng.RestoreWorktree(ctx, snapshotID)
	if err != nil {
		out.Warn("Could not restore the uncommitted changes from before '%s': %v", command, err)
		return
	}
	if restored {
		out.Info("Restored the uncommitted changes you had before '%s'.", command)
	}
}
