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
	for _, changed := range []bool{false, true} {
		name := "equivalent remote chain"
		if changed {
			name = "different message at tip"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewRemoteScenario(t).WithLinearStack3()
			s.RunGit("push", "origin", "a", "b", "c")
			remote, err := s.Scene.Repo.RunGitCommandAndGetOutput("remote", "get-url", "origin")
			require.NoError(t, err)
			mock := testhelpers.NewMockGitHubServerConfig()
			branches := engine.BranchesFromNames(s.Engine, []string{"a", "b", "c"})
			for i, b := range branches {
				number := git.PRNumber(101 + i)
				seedMockPR(mock, b.Name(), b.ParentOrTrunk(), int(number))
				require.NoError(t, s.Engine.UpsertPrInfo(ctx, b, testhelpers.NewTestPrInfo(number)))
			}
			client, owner, repo := testhelpers.NewMockGitHubClient(t, mock)
			s.Context.GitHubClient = testhelpers.NewMockGitHubClientInterface(client, owner, repo, mock)
			s.Checkout("c")
			plan, _, err := CreateMergePlan(ctx, s.Engine, s.Context.Output, s.Context.GitHub(), CreatePlanOptions{Strategy: StrategyBottomUp})
			require.NoError(t, err)
			require.Len(t, plan.BranchesToMerge, 3)
			_, err = s.Engine.SetLocked(ctx, branches, engine.LockReasonDraining)
			require.NoError(t, err)

			// Simulate GitHub merging a, then replaying b and c with a
			// different committer while stackit still has the old refs.
			s.RunGit("checkout", "--detach", "a").RunGit("commit", "--allow-empty", "-m", "land a")
			s.RunGit("push", "origin", "HEAD:main")
			for _, branch := range []string{"b", "c"} {
				s.RunGit("-c", "user.name=GitHub", "cherry-pick", branch)
				if changed && branch == "c" {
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
			if changed {
				require.ErrorContains(t, err, "remote rewrite of c")
			} else {
				require.NoError(t, err)
				require.Equal(t, "main", remoteMetadataParent(t, s.Scene.Repo, remote, "b"))
				require.Equal(t, "b", remoteMetadataParent(t, s.Scene.Repo, remote, "c"))
			}
			after, err := s.Git.FetchRemoteShas(ctx, "origin")
			require.NoError(t, err)
			for _, branch := range branches[1:] {
				tip, err := branch.Revision(ctx)
				require.NoError(t, err)
				require.Equal(t, remoteTips[branch.Name()], after[branch.Name()])
				if changed {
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
