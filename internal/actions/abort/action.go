package abort

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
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
	eng := deps.Engine
	out := deps.Out

	rebaseInProgress := eng.IsRebaseInProgress(ctx)
	mergeInProgress := eng.IsMergeInProgress(ctx)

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

	// Mark the rollback as begun before unwinding Git's operation, so a retry
	// after a failed restore is still recognized as this abort.
	if hasContinuation && !continuation.RollbackPending {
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

	// Keep the rollback binding until restoration succeeds. In particular,
	// an untracked-file collision can be resolved and the abort retried even
	// though Git's rebase has already been unwound.
	if err := restoreBoundSnapshot(ctx, deps, continuation); err != nil {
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
func restoreBoundSnapshot(ctx context.Context, deps Deps, continuation *config.ContinuationState) error {
	eng := deps.Engine
	out := deps.Out

	if continuation == nil || continuation.SnapshotID == "" {
		out.Info("Operation aborted. It recorded no rollback point, so branches are as it left them.")
		out.Info("Use %s to roll back to an earlier state.", output.Cyan("stackit undo"))
		return nil
	}

	snapshot, err := eng.LoadSnapshot(continuation.SnapshotID)
	if err != nil {
		// The snapshot aged out of the undo stack (undo.depth) or was removed
		// by hand. Guessing at a different one is what this function exists to
		// prevent.
		out.Warn("The rollback point recorded for this operation is no longer available.")
		out.Info("Operation aborted; branches are as it left them. Use %s to roll back to an earlier state.", output.Cyan("stackit undo"))
		return nil //nolint:nilerr // a missing snapshot is reported, not an abort failure
	}

	out.Info("Restoring to state before %s started...", output.Cyan("stackit "+snapshot.Command))
	if err := eng.RestoreSnapshot(ctx, continuation.SnapshotID); err != nil {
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
