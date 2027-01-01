package abort

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
	if checkpoint != "" && gitReplayedHEAD(ctx, eng, revision, checkpoint) {
		return nil
	}
	if snapshot != nil && snapshotKeepsRevision(ctx, eng, snapshot, revision) {
		return nil
	}
	return errors.New("detached HEAD changed since the conflict began or Stackit cannot verify its rebase progress. Keep the commit on a branch, then run 'git rebase --abort' followed by 'stackit abort' to cancel, or run 'stackit continue' to finish the rebase")
}

// Start at the current HEAD and walk back to the checkpoint. Require each
// replayed commit's parent to match the previous reflog entry, so a missing
// reflog entry cannot hide an ordinary commit. Missing or unfamiliar entries
// cause refusal. A finished detached rebase may have no finish entry.
func gitReplayedHEAD(ctx context.Context, eng Engine, revision, checkpoint string) bool {
	if revision == checkpoint {
		return true
	}
	log, err := eng.GetReflog(ctx, -1, "%H%x09%P%x09%gs")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(log, "\n") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 || fields[0] != revision {
			return false
		}
		if revision == checkpoint {
			return true
		}
		action, _, ok := strings.Cut(fields[2], ":")
		if !ok || (action != "rebase (continue)" && action != "rebase (pick)") {
			return false
		}
		revision = fields[1]
	}
	return false
}
