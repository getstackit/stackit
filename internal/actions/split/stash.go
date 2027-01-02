package split

import (
	"context"
	"fmt"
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

// publishRemaining binds both publication and rollback to the tips this
// split actually saw. A concurrent Git writer owns any subsequent tip.
func publishRemaining(ctx context.Context, eng changeSplitEngine, guard *actions.RewriteGuard, branch, before string) error {
	after, err := eng.GetCommitSHA(ctx, "HEAD", 0)
	if err != nil {
		return err
	}
	if err := eng.UpdateBranchRefCAS(ctx, git.BranchRefUpdate{Branch: branch, ExpectedOld: before, NewRevision: after}); err != nil {
		return fmt.Errorf("failed to update branch reference: %w", err)
	}
	guard.RestoreRefTo(before, after)
	return nil
}

type splitSelection struct {
	apply  func() error
	finish func() error
}

// stashAndCommitRemaining sets aside the staged selection and commits what
// stays on the original branch. On failure the guard pops the selection before
// restoring the branch. Never retry a conflicted pop during rollback.
func stashAndCommitRemaining(ctx context.Context, eng changeSplitEngine, guard *actions.RewriteGuard, kind, message string) (*splitSelection, error) {
	marker := fmt.Sprintf("stackit-split-%s-%d", kind, time.Now().UnixNano())
	saved, err := eng.SaveSplit(ctx, marker)
	if err != nil {
		return nil, fmt.Errorf("failed to save staged changes: %w", err)
	}
	pop := sync.OnceValue(func() error {
		if err := eng.RestoreSplit(context.WithoutCancel(ctx), saved); err != nil {
			return fmt.Errorf("failed to restore selection: %w. Inspect %s before recovering the split manually", err, saved.Ref)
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
	return &splitSelection{apply: pop, finish: func() error {
		if err := eng.FinishSplit(context.WithoutCancel(ctx), saved); err != nil {
			return fmt.Errorf("split published but failed to release %s: %w", saved.Ref, err)
		}
		return nil
	}}, nil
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
