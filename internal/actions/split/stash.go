package split

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

// changeSplitEngine is shared by file and hunk splits.
type changeSplitEngine interface {
	engine.BranchReader
	engine.BranchWriter
	engine.StackRewriter
}

// stashAndCommitRemaining sets aside the staged selection and commits what
// stays on the original branch. On failure the guard pops the selection before
// restoring the branch. Never retry a conflicted pop during rollback.
func stashAndCommitRemaining(ctx context.Context, eng changeSplitEngine, guard *actions.RewriteGuard, kind, message string) (func() error, error) {
	marker := fmt.Sprintf("stackit-split-%s-%d", kind, time.Now().UnixNano())
	if _, err := eng.StashPushStaged(ctx, marker); err != nil {
		return nil, fmt.Errorf("failed to stash staged changes: %w", err)
	}
	if _, err := splitStashRef(ctx, eng, marker); err != nil {
		return nil, err
	}
	pop := sync.OnceValue(func() error {
		// Rollback pops too, so a canceled split must still get here.
		ctx := context.WithoutCancel(ctx)
		// Stash indices can shift if another worktree pushes a stash.
		ref, err := splitStashRef(ctx, eng, marker)
		if err == nil {
			err = eng.StashPopRef(ctx, ref)
		}
		if err != nil {
			return fmt.Errorf("failed to pop stash: %w. Recovery: check 'git stash list' for %s and resolve any conflicts manually", err, marker)
		}
		return nil
	})
	guard.OnRestore(func() { _ = pop() })

	if err := eng.StageAll(ctx); err != nil {
		return nil, fmt.Errorf("failed to stage remaining changes: %w", err)
	}
	if err := eng.Commit(ctx, git.CommitOptions{Message: message, NoVerify: true}); err != nil {
		return nil, fmt.Errorf("failed to commit remaining changes: %w", err)
	}
	return pop, nil
}

func commitExtractedChanges(ctx context.Context, eng engine.CommitOperations, message string) error {
	if err := eng.StageAll(ctx); err != nil {
		return fmt.Errorf("failed to stage extracted changes: %w. Recovery: run 'git add -A && git commit' to complete", err)
	}
	if err := eng.Commit(ctx, git.CommitOptions{Message: message, NoVerify: true}); err != nil {
		return fmt.Errorf("failed to commit extracted changes: %w. Recovery: run 'git commit' to complete", err)
	}
	return nil
}

// splitStashRef returns the exact ref created for this split operation. A
// split must never fall back to stash@{0}: users may create another stash
// while recovering from an error, and popping that stash loses their work.
func splitStashRef(ctx context.Context, eng changeSplitEngine, marker string) (string, error) {
	list, err := eng.StashList(ctx)
	if err != nil {
		return "", fmt.Errorf("list stashes: %w", err)
	}
	for line := range strings.SplitSeq(list, "\n") {
		ref, message, ok := strings.Cut(line, ":")
		if ok && strings.HasSuffix(strings.TrimSpace(message), ": "+marker) {
			return strings.TrimSpace(ref), nil
		}
	}
	return "", fmt.Errorf("split stash %q was not found", marker)
}
