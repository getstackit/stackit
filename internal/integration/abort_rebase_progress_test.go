package integration

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

func TestAbortAfterGitRebaseProgress(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name              string
		skip              bool
		finished          bool
		attached          bool
		legacy            bool
		legacyMovedBranch bool
		manualCommit      bool
		expireCommit      bool
	}{
		{name: "continue live"},
		{name: "skip live", skip: true},
		{name: "continue finished", finished: true},
		{name: "skip finished", skip: true, finished: true},
		{name: "continue attached", finished: true, attached: true},
		{name: "legacy live", legacy: true},
		{name: "legacy finished", legacy: true, finished: true},
		{name: "legacy moved branch", legacy: true, legacyMovedBranch: true},
		{name: "legacy manual commit", legacy: true, manualCommit: true},
		{name: "manual commit live", manualCommit: true},
		{name: "manual commit finished", manualCommit: true, finished: true},
		{name: "missing reflog entry", manualCommit: true, expireCommit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("first", "base\n").WriteFile("second", "base\n").Git("commit -m base")
			var earlier, moved string
			if !tc.legacy || tc.legacyMovedBranch {
				sh.WriteFile("early", "earlier change\n").Run("create a -m a").Checkout("main")
				earlier = sh.revParse("a")
			}
			sh.WriteFile("first", "child\n").Run("create z -m first-conflict")
			sh.WriteFile("middle", "clean replay\n").Git("commit -m clean-replay")
			sh.WriteFile("second", "child\n").Git("commit -m second-conflict")
			child := sh.revParse("z")
			sh.Checkout("main").WriteFile("first", "trunk\n").WriteFile("second", "trunk\n").Git("commit -m trunk")
			main := sh.revParse("main")
			sh.RunExpectError("restack --all-stacks").OutputContains("Conflicted files")
			conflict := sh.revParse("HEAD")
			if earlier != "" {
				moved = sh.revParse("a")
				require.NotEqual(t, earlier, moved)
			}
			if tc.legacy {
				state, err := config.GetContinuationState(sh.Dir())
				require.NoError(t, err)
				state.AbortRollback = nil
				state.RestackMoves = nil
				require.NoError(t, config.PersistContinuationState(sh.Dir(), state))
			}

			if tc.skip {
				sh.gitAllowError("rebase", "--skip")
			} else {
				sh.WriteFile("first", "resolved first\n")
				if tc.manualCommit {
					sh.Git("commit -m manual-resolution")
				}
				sh.gitAllowError("-c", "core.editor=true", "rebase", "--continue")
			}
			sh.OutputContains("CONFLICT")
			require.NotEqual(t, conflict, sh.revParse("HEAD"), "Git replayed the clean middle commit")
			if tc.expireCommit {
				sh.Git("reflog delete --rewrite HEAD@{1}")
			}
			if tc.finished {
				if tc.skip {
					sh.Git("rebase --skip")
				} else {
					sh.WriteFile("second", "resolved second\n").Git("-c core.editor=true rebase --continue")
				}
			}
			var replay string
			if tc.attached {
				replay = sh.revParse("HEAD")
				sh.Git("tag saved-replay HEAD").Checkout("main")
			}
			if tc.legacyMovedBranch {
				head := sh.revParse("HEAD")
				sh.RunExpectError("abort --force").OutputContains("older continuation").OutputContains("git rebase --abort")
				require.Equal(t, head, sh.revParse("HEAD"))
				sh.Git("rebase --abort").RunExpectError("abort --force").OutputContains("tip changed")
				require.Equal(t, moved, sh.revParse("a"))
				return
			}

			if tc.manualCommit || (tc.legacy && tc.finished) {
				saved := sh.revParse("HEAD")
				if tc.finished {
					sh.RunExpectError("abort --force").OutputContains("Keep the commit on a branch").OutputContains("git switch --detach " + child)
				} else {
					sh.RunExpectError("abort --force").OutputContains("git rebase --abort").OutputContains("stackit abort")
				}
				require.Equal(t, saved, sh.revParse("HEAD"))
				if moved != "" {
					require.Equal(t, moved, sh.revParse("a"))
				}
				state, err := config.GetContinuationState(sh.Dir())
				require.NoError(t, err)
				require.False(t, state.RollbackPending)
				sh.Git("tag saved-replay HEAD")
				if tc.finished {
					sh.Git("switch --detach " + child)
				} else {
					sh.Git("rebase --abort")
				}
				sh.Run("abort --force").OnBranch("main")
				require.Equal(t, saved, sh.revParse("saved-replay"))
			} else {
				sh.Run("abort --force").OnBranch("main")
			}
			if earlier != "" {
				require.Equal(t, earlier, sh.revParse("a"))
			}
			if replay != "" {
				require.Equal(t, replay, sh.revParse("saved-replay"))
			}
			require.Equal(t, child, sh.revParse("z"))
			require.Equal(t, main, sh.revParse("main"))
			_, err := config.GetContinuationState(sh.Dir())
			require.Error(t, err)
		})
	}
}

// A later conflict must not make earlier ordinary commits disposable, whether
// they're still on detached HEAD or have reached the completed branch.
func TestAbortAfterStackitContinue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                      string
		manual, retry, nextBranch bool
	}{
		{name: "same branch"},
		{name: "manual", manual: true},
		{name: "failed retry", manual: true, retry: true},
		{name: "next branch", nextBranch: true},
		{name: "manual next branch", manual: true, nextBranch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("first", "base\n").WriteFile("second", "base\n").Git("commit -m base")
			sh.WriteFile("first", "child\n").Run("create child -m first")
			sh.WriteFile("middle", "clean replay\n").Git("commit -m clean-replay")
			sh.WriteFile("second", "child\n")
			if tc.nextBranch {
				sh.Run("create top -m second")
			} else {
				sh.Git("commit -m second")
			}
			child := sh.revParse("child")
			sh.Checkout("main").WriteFile("first", "trunk\n").WriteFile("second", "trunk\n").Git("commit -m trunk")
			sh.RunExpectError("restack --all-stacks").OutputContains("Conflicted files")
			sh.WriteFile("first", "resolved\n")
			var extra string
			if tc.manual {
				sh.Git("commit -m resolution").WriteFile("extra", "new work\n").Git("commit -m unrelated")
				extra = sh.revParse("HEAD")
			}
			if tc.retry {
				sh.gitAllowError("-c", "core.editor=true", "rebase", "--continue")
				sh.OutputContains("CONFLICT")
			}
			sh.RunExpectError("continue").OutputContains("Conflicted files")
			sh.Git("diff --name-only --diff-filter=U").OutputContains("second")
			if !tc.manual {
				sh.Run("abort --force").OnBranch("main")
				require.Equal(t, child, sh.revParse("child"))
				return
			}
			ref := "HEAD"
			if tc.nextBranch {
				ref = "child"
			}
			saved := sh.revParse(ref)
			sh.Git("merge-base --is-ancestor " + extra + " " + saved)
			sh.RunExpectError("abort --force").OutputContains("stackit continue")
			require.Equal(t, saved, sh.revParse(ref))
			sh.WriteFile("second", "resolved\n").Run("continue")
			sh.Git("merge-base --is-ancestor " + extra + " child")
		})
	}
}
