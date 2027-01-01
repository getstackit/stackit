package merge

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type nativeDrainConfig struct{}

func (nativeDrainConfig) GitHubStack() bool               { return true }
func (nativeDrainConfig) LinearStacks() bool              { return true }
func (nativeDrainConfig) MergeMethod() github.MergeMethod { return "" }

func TestDrainReusesNativeRestack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		changed  bool // GitHub's rewrite of c has a different message
		worktree bool
		unlocked bool // the branches were never locked for draining
	}{
		{name: "equivalent remote chain"},
		{name: "equivalent worktree chain", worktree: true},
		{name: "different message at tip", changed: true},
		{name: "branches not locked for draining", unlocked: true},
	}
	for _, tt := range tests {
		refused := tt.changed || tt.unlocked
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewRemoteScenario(t).WithLinearStack3()
			if tt.worktree {
				s.CreateBranchFromQuiet("anchor", "main").TrackBranch("anchor", "main")
				require.NoError(t, s.Engine.SetBranchType(ctx, s.Engine.GetBranch("anchor"), git.BranchTypeWorktreeAnchor))
				s.TrackBranch("a", "anchor")
			}
			s.RunGit("push", "origin", "a", "b", "c")
			remote, err := s.Scene.Repo.RunGitCommandAndGetOutput("remote", "get-url", "origin")
			require.NoError(t, err)
			mock := testhelpers.NewMockGitHubServerConfig()
			branches := engine.BranchesFromNames(s.Engine, []string{"a", "b", "c"})
			topology := s.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
			for i, b := range branches {
				number := git.PRNumber(101 + i)
				seedMockPR(mock, b.Name(), topology.PRBase(b.Name()), int(number))
				require.NoError(t, s.Engine.UpsertPrInfo(ctx, b, testhelpers.NewTestPrInfo(number)))
			}
			client, owner, repo := testhelpers.NewMockGitHubClient(t, mock)
			s.Context.GitHubClient = testhelpers.NewMockGitHubClientInterface(client, owner, repo, mock)
			s.Checkout("c")
			plan, validation, err := CreateMergePlan(ctx, s.Engine, s.Context.Output, s.Context.GitHub(), CreatePlanOptions{Strategy: StrategyBottomUp})
			require.NoError(t, err)
			require.True(t, validation.Valid, validation.Errors)
			require.Len(t, plan.BranchesToMerge, 3)
			if !tt.unlocked {
				_, err = s.Engine.SetLocked(ctx, branches, engine.LockReasonDraining)
				require.NoError(t, err)
			}

			// Simulate GitHub merging a, then replaying b and c with a
			// different committer while stackit still has the old refs.
			s.RunGit("checkout", "--detach", "a").RunGit("commit", "--allow-empty", "-m", "land a")
			s.RunGit("push", "origin", "HEAD:main")
			for _, branch := range []string{"b", "c"} {
				s.RunGit("-c", "user.name=GitHub", "cherry-pick", branch)
				if tt.changed && branch == "c" {
					s.RunGit("commit", "--amend", "-m", "other work")
				}
				s.RunGit("push", "origin", "+HEAD:"+branch)
			}
			s.Checkout("c")
			remoteTips, err := s.Git.FetchRemoteShas(ctx, "origin")
			require.NoError(t, err)
			deps := DepsFrom(s.Context)
			deps.Submit.Config = nativeDrainConfig{}
			err = syncAfterDrainMerge(ctx, deps, 101, plan.BranchesToMerge[1:], NullProgressHandler{})
			if refused {
				require.ErrorIs(t, err, engine.ErrRemoteRestackMismatch)
				require.ErrorContains(t, err, "Nothing was pushed")
				require.ErrorContains(t, err, "stackit submit --stack --update-only --branch b")
			} else {
				require.NoError(t, err)
				parent := "main"
				if tt.worktree {
					parent = "anchor"
				}
				require.Equal(t, parent, s.Engine.GetBranch("b").ParentOrTrunk())
				metadata := remoteBranchMetadata(t, s.Scene.Repo, remote, "b")
				require.Equal(t, parent, metadata.ParentBranchName)
				if tt.worktree {
					require.Equal(t, parent, metadata.PRInfo.TrunkAnchor)
					require.Equal(t, new("main"), metadata.PRInfo.Base)
				} else {
					require.Empty(t, metadata.PRInfo.TrunkAnchor)
				}
				require.Equal(t, "main", s.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical).PRBase("b"))
				require.Equal(t, "b", remoteMetadataParent(t, s.Scene.Repo, remote, "c"))
			}
			after, err := s.Git.FetchRemoteShas(ctx, "origin")
			require.NoError(t, err)
			for _, branch := range branches[1:] {
				tip, err := branch.Revision(ctx)
				require.NoError(t, err)
				require.Equal(t, remoteTips[branch.Name()], after[branch.Name()])
				if refused {
					require.NotEqual(t, remoteTips[branch.Name()], tip)
				} else {
					require.Equal(t, remoteTips[branch.Name()], tip)
					require.False(t, branch.NeedsRestack(ctx))
				}
			}
		})
	}
}

func TestDrainLeavesUnchangedRemoteForSubmit(t *testing.T) {
	t.Parallel()
	s := scenario.NewRemoteScenario(t).WithLinearStack3()
	s.RunGit("push", "origin", "a", "b", "c")
	ctx := t.Context()
	names := []string{"a", "b", "c"}
	before := s.Engine.BatchRevisions(ctx, engine.BranchesFromNames(s.Engine, names))
	adopted, err := s.Engine.ReuseDrainRestack(ctx, names, before)
	require.NoError(t, err)
	require.Nil(t, adopted)
}

func TestDrainRefusesMissingRemoteBranch(t *testing.T) {
	t.Parallel()
	s := scenario.NewRemoteScenario(t).WithLinearStack3()
	s.RunGit("push", "origin", "a", "b")
	ctx := t.Context()
	names := []string{"a", "b", "c"}
	before := s.Engine.BatchRevisions(ctx, engine.BranchesFromNames(s.Engine, names))
	adopted, err := s.Engine.ReuseDrainRestack(ctx, names, before)
	require.ErrorContains(t, err, "missing remote branch c")
	require.Nil(t, adopted)
}
