package actions_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestRefreshedPRKeepsConsolidationOwnerOnlyWhileLocked(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		lock  engine.LockReason
		owner string
	}{
		{name: "consolidating lock keeps the owner", lock: engine.LockReasonConsolidating, owner: "stack-merge-x"},
		{name: "user lock drops the owner", lock: engine.LockReasonUser, owner: ""},
		{name: "unlocked drops the owner", lock: engine.LockReasonNone, owner: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
				WithStack(map[string]string{"feature": "main"})
			ctx := t.Context()
			n := git.PRNumber(7)
			require.NoError(t, s.Engine.BatchUpsertPrInfo(ctx, map[string]*engine.PrInfo{
				"feature": {Number: &n, State: git.PRStateOpen, MergeBranch: "stack-merge-x"},
			}))
			if tt.lock.IsLocked() {
				_, err := s.Engine.SetLocked(ctx, engine.Branches{s.Engine.GetBranch("feature")}, tt.lock)
				require.NoError(t, err)
			}

			info := actions.RefreshedPR(s.Engine.GetBranch("feature"), &github.PullRequestInfo{Number: n, State: git.PRStateOpen})
			require.Equal(t, tt.owner, info.MergeBranch)
		})
	}
}
