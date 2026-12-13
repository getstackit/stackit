package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/getstackit/stackit/internal/engine"
)

// RemovalPolicy makes the destructive intent of worktree removal explicit.
type RemovalPolicy uint8

const (
	RemovalRespectChanges RemovalPolicy = iota
	RemovalDiscardChanges
	RemovalAutomatic // Sync must also protect ignored files.
)

// DiscardsChanges reports whether removal may discard uncommitted changes.
func (p RemovalPolicy) DiscardsChanges() bool {
	return p == RemovalDiscardChanges
}

// WorktreeRemover removes linked worktrees.
type WorktreeRemover interface {
	ListIgnoredFiles(ctx context.Context, path engine.WorktreePath) ([]string, error)
	RemoveWorktree(ctx context.Context, path engine.WorktreePath) error
	ForceRemoveWorktree(ctx context.Context, path engine.WorktreePath) error
}

// RemovePath removes a linked worktree when its directory exists. A missing
// directory is not an error: callers can prune Git's stale administrative
// entry according to their own lifecycle policy.
func RemovePath(ctx context.Context, eng WorktreeRemover, path engine.WorktreePath, policy RemovalPolicy) (removed bool, err error) {
	if _, err := os.Stat(path.String()); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("inspect worktree path %s: %w", path, err)
	}

	if policy == RemovalAutomatic {
		if err := CheckAutomaticRemoval(ctx, eng, path); err != nil {
			return false, err
		}
	}
	if policy.DiscardsChanges() {
		if err := eng.ForceRemoveWorktree(ctx, path); err != nil {
			return false, err
		}
	} else if err := eng.RemoveWorktree(ctx, path); err != nil {
		return false, err
	}
	return true, nil
}

// CheckAutomaticRemoval protects local files Git silently discards even on
// non-forced worktree removal. Explicit user-requested removals use Git's rules.
func CheckAutomaticRemoval(ctx context.Context, eng WorktreeRemover, path engine.WorktreePath) error {
	ignored, err := eng.ListIgnoredFiles(ctx, path)
	if err != nil {
		return err
	}
	if len(ignored) != 0 {
		return fmt.Errorf("worktree %s contains ignored files. Move them out before retrying sync", path)
	}
	return nil
}
