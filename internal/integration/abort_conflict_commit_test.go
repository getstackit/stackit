package integration

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

func TestAbortPreservesFirstAttemptCommit(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"live branch", "live detached", "no snapshot", "unwound branch", "unwound detached", "continued", "replayed"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("shared", "a\n").Run("create a -m a")
			base := sh.revParse("a")
			sh.WriteFile("child", "a clean first commit\n").Run("create b -m child")
			sh.WriteFile("shared", "b\n").Git("commit -m conflict")
			if scenario == "continued" {
				sh.WriteFile("shared", "c\n").Run("create c -m c")
			}
			child := sh.revParse("b")
			if scenario == "no snapshot" {
				sh.Git("config stackit.undo.enabled false")
			}
			sh.Checkout("a").WriteUnstaged("shared", "amended\n").
				RunExpectError("modify -a").OutputContains("Conflicted files")
			amended := sh.revParse("a")
			require.NotEqual(t, amended, sh.revParse("HEAD"), "Git replayed the first child commit")
			if scenario == "replayed" {
				sh.Run("abort --force").OnBranch("a")
				require.Equal(t, base, sh.revParse("a"))
				require.Equal(t, child, sh.revParse("b"))
				require.Equal(t, "amended\n", sh.fileContent("shared"))
				return
			}
			var savedRef, message, guidance string
			switch scenario {
			case "live branch", "continued":
				peer := filepath.Join(t.TempDir(), "peer")
				sh.Git("worktree add " + peer + " a").
					Git("-C " + peer + " commit --allow-empty -m later").
					Git("worktree remove " + peer)
				savedRef, message, guidance = "a", "tip changed", "stackit continue"
				if scenario == "continued" {
					sh.WriteFile("shared", "resolved b\n").RunExpectError("continue").OutputContains("Conflicted files")
					require.NotEqual(t, child, sh.revParse("b"))
					child = sh.revParse("b")
				}
			case "live detached", "no snapshot":
				sh.WriteFile("shared", "resolved\n").Git("commit -m later")
				savedRef, message, guidance = "HEAD", "detached HEAD changed", "stackit continue"
			case "unwound branch":
				sh.Git("rebase --abort").Checkout("a").Git("commit --allow-empty -m later")
				savedRef, message, guidance = "a", "tip changed", "stackit restack"
			case "unwound detached":
				sh.Git("rebase --abort").Git("commit --allow-empty -m later")
				savedRef, message, guidance = "HEAD", "detached HEAD changed", "Keep the commit on a branch"
			}
			saved, head := sh.revParse(savedRef), sh.revParse("HEAD")
			sh.RunExpectError("abort --force").OutputContains(message).OutputContains(guidance).OutputNotContains("stackit undo")
			require.Equal(t, head, sh.revParse("HEAD"))
			require.Equal(t, saved, sh.revParse(savedRef))
			require.Equal(t, child, sh.revParse("b"))
			continuation, err := config.GetContinuationState(sh.Dir())
			require.NoError(t, err)
			require.False(t, continuation.RollbackPending)
			if scenario == "no snapshot" {
				require.Empty(t, continuation.SnapshotID)
			}
			if scenario == "live detached" || scenario == "no snapshot" {
				sh.Git("branch keep-resolution HEAD").Run("continue").OnBranch("b")
				require.Equal(t, saved, sh.revParse("keep-resolution"))
				require.Equal(t, saved, sh.revParse("b"))
			}
		})
	}
}
