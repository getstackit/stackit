package abort

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

// Git's abort discards the detached rebase HEAD. Both Git's sequencer and an
// ordinary commit can advance it without moving the original branch.
func checkConflictHead(ctx context.Context, eng Engine, repoRoot string, state *config.ContinuationState, snapshot *engine.Snapshot) error {
	revision, err := eng.GetBranch("HEAD").Revision(ctx)
	if err != nil {
		return fmt.Errorf("could not verify the checkout tip before abort: %w", err)
	}
	checkpoint := ""
	if state.AbortRollback != nil {
		checkpoint = state.AbortRollback.ConflictHead
	}
	// Legacy states lack a conflict checkpoint. Require Git's original
	// tip and base to match, and prove the entire replay from its base.
	if checkpoint == "" && git.MatchesDetachedRebase(repoRoot, state.ExpectedBranchRevision, state.RebasedBranchBase) {
		checkpoint = state.RebasedBranchBase
	}
	if git.ReplayedHEAD(ctx, eng, revision, checkpoint) {
		return nil
	}
	if snapshot != nil && snapshotKeepsRevision(ctx, eng, snapshot, revision) {
		return nil
	}
	return errors.New("detached HEAD changed since the conflict began or Stackit cannot verify its rebase progress. Keep the commit on a branch, then run 'git rebase --abort' followed by 'stackit abort' to cancel, or run 'stackit continue' to finish the rebase")
}
