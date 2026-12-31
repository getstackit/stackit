package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/worktree/session"
)

// RemovalPolicy makes the destructive intent of worktree removal explicit.
type RemovalPolicy uint8

const (
	RemovalRespectChanges RemovalPolicy = iota
	RemovalDiscardChanges
	RemovalCleanup   // Preserve interrupted sessions even if the worker exited during cleanup.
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
	if policy == RemovalAutomatic || policy == RemovalCleanup {
		err = RemoveInactive(ctx, eng, path)
	} else {
		err = session.WithCheckoutLock(path, func() error {
			if reason := session.Read(path).RemovalBlocker(); reason != "" {
				return fmt.Errorf("worktree %s: %s", path, reason)
			}
			if policy.DiscardsChanges() {
				return eng.ForceRemoveWorktree(ctx, path)
			}
			return eng.RemoveWorktree(ctx, path)
		})
	}
	return err == nil, err
}

// RemoveInactive rechecks the session after preflight and holds the same
// lock as Claim through Git's removal, including for automatic cleanup
// outside the worktree commands.
func RemoveInactive(ctx context.Context, eng interface {
	RemoveWorktree(context.Context, engine.WorktreePath) error
}, path engine.WorktreePath) error {
	return session.WithCheckoutLock(path, func() error {
		if reason := session.Read(path).CleanupBlocker(); reason != "" {
			return fmt.Errorf("worktree %s: %s", path, reason)
		}
		return eng.RemoveWorktree(ctx, path)
	})
}

// ErrIgnoredFiles identifies a checkout Git would silently discard local files from.
var ErrIgnoredFiles = errors.New("contains ignored files")

// Show a bounded sample of top-level entries, even for large build caches.
func ignoredEntries(files []string) string {
	var entries []string
	seen := make(map[string]bool)
	for _, file := range files {
		root, _, nested := strings.Cut(file, "/")
		if nested {
			root += "/"
		}
		if seen[root] {
			continue
		}
		if len(entries) == 3 {
			entries = append(entries, "…")
			break
		}
		seen[root] = true
		entries = append(entries, strconv.Quote(root))
	}
	return strings.Join(entries, ", ")
}

// CheckAutomaticRemoval protects local files Git silently discards even on
// non-forced worktree removal. Explicit user-requested removals use Git's rules.
func CheckAutomaticRemoval(ctx context.Context, eng WorktreeRemover, path engine.WorktreePath) error {
	if reason := session.Read(path).CleanupBlocker(); reason != "" {
		return fmt.Errorf("worktree %s: %s", path, reason)
	}
	ignored, err := eng.ListIgnoredFiles(ctx, path)
	if err != nil {
		return err
	}
	if len(ignored) != 0 {
		return fmt.Errorf("worktree %s %w (%s)", path, ErrIgnoredFiles, ignoredEntries(ignored))
	}
	return nil
}
