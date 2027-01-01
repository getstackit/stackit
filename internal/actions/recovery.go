package actions

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
)

// RecoveryEngine is the engine surface shared by the commands that unwind a
// halted operation (abort, undo): abandoning Git's in-progress rebase or merge
// and rolling refs and the working tree back to a snapshot. Each command
// embeds it in its own consumer-side interface alongside the few extra methods
// it needs.
type RecoveryEngine interface {
	IsRebaseInProgress(ctx context.Context) bool
	IsMergeInProgress(ctx context.Context) bool
	RebaseAbort(ctx context.Context) error
	MergeAbort(ctx context.Context) error
	WorktreeHasEditsBlockingRestore(ctx context.Context, worktreePath engine.WorktreePath) (bool, error)
	RestoreSnapshot(ctx context.Context, snapshotID string) error
	RestoreWorktree(ctx context.Context, snapshotID string) (bool, error)
}

// CheckRestoreWorktree runs after unwinding Git's rebase or merge, so a
// conflict resolution doesn't block abort. Any tracked edits left now are
// the user's own. A snapshot restore can hard-reset them away, even if Git
// first carries them across a checkout. RestoreSnapshot checks untracked
// collisions separately against the target tree.
func CheckRestoreWorktree(ctx context.Context, eng RecoveryEngine, root, command string) error {
	dirty, err := eng.WorktreeHasEditsBlockingRestore(ctx, engine.WorktreePath(root))
	if err != nil {
		return fmt.Errorf("failed to check for uncommitted changes: %w", err)
	}
	if dirty {
		return fmt.Errorf("you have uncommitted changes that %s could overwrite. Run 'git stash' and retry 'stackit %s'", command, command)
	}
	return nil
}
