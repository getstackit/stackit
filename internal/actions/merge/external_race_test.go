package merge

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

// Both selections start unlocked. The shorter stack publishes after the
// longer one has read its leases but before it can push.
func TestExternalCompetingReservations(t *testing.T) {
	t.Parallel()
	full, forge := queueFixture(t)
	prefix := *full
	ctx := t.Context()
	err := full.Prepare(ctx, "f", false, func(*Plan) error {
		require.NoError(t, prefix.Prepare(ctx, "c", false, acceptPlan))
		return nil
	})
	require.ErrorContains(t, err, "atomic publication failed")
	require.True(t, full.Result.Retryable)
	require.Equal(t, 1, forge.creates)
	winner := prefix.Result.Consolidation
	loser := full.Result.Consolidation
	require.NotEqual(t, winner.Branch, loser.Branch)
	refs, err := full.refs(ctx, headRef(winner.Branch), headRef(loser.Branch))
	require.NoError(t, err)
	require.Equal(t, winner.SHA, refs[headRef(winner.Branch)])
	require.Empty(t, refs[headRef(loser.Branch)])
	s, err := full.snapshot(ctx, full.Result.Preparation)
	require.NoError(t, err)
	require.Empty(t, s.remote[git.MetadataRefName(loser.Branch)])
	for i, member := range full.Result.Members {
		ref := git.MetadataRefName(member.Branch)
		if i >= len(prefix.Result.Members) {
			require.Empty(t, s.remote[ref], "no partial publication of %s", ref)
			continue
		}
		for _, sha := range []string{s.remote[ref], s.local[ref]} {
			meta, err := full.metadata(ctx, sha)
			require.NoError(t, err)
			require.Equal(t, git.LockReasonConsolidating, meta.GetLockReason())
			require.Equal(t, &winner.Branch, meta.GetPrInfo().MergeBranch)
		}
	}
}

// Interrupt just after Git accepted the atomic push, before local locks or
// GitHub operations. A retry must reconstruct the actual remote outcome.
type lostPushReply struct {
	git.Runner
	lost bool
}

func (g *lostPushReply) Run(ctx context.Context, args ...string) (string, error) {
	out, err := g.Runner.Run(ctx, args...)
	if err == nil && !g.lost && len(args) > 0 && args[0] == "push" {
		g.lost = true
		return "", errors.New("lost push reply")
	}
	return out, err
}

func TestExternalLostPushReply(t *testing.T) {
	t.Parallel()
	for _, next := range []string{"abort", "retry"} {
		t.Run(next, func(t *testing.T) {
			t.Parallel()
			e, f := queueFixture(t)
			ctx := t.Context()
			e.git = &lostPushReply{Runner: e.git}
			require.ErrorContains(t, e.Prepare(ctx, "f", false, acceptPlan), "lost push reply")
			require.True(t, e.Result.Retryable)
			c := *e.Result.Consolidation
			require.Zero(t, f.creates)
			if next == "abort" {
				require.NoError(t, e.Reconcile(ctx, c, true, acceptCandidate))
				require.Error(t, e.Prepare(ctx, "f", false, acceptPlan))
				require.Equal(t, mismatch, e.Result.Code)
				require.Zero(t, f.creates)
				return
			}
			require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
			require.True(t, e.Result.Reused)
			require.Equal(t, c.SHA, e.Result.Consolidation.SHA)
			require.Equal(t, 1, f.creates)
		})
	}
}
