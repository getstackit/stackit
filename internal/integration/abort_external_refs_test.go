package integration

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAbortExternalBranches(t *testing.T) {
	for _, change := range []string{"created", "deleted", "renamed", "stacked", "saved", "late"} {
		t.Run(change, func(t *testing.T) {
			sh := NewTestShellInProcess(t)
			sh.WriteFile("shared", "base").Git("commit -m base")
			sh.Git("branch unrelated")
			unrelated := sh.revParse("unrelated")
			sh.WriteFile("early", "a").Run("create a -m a").Checkout("main")
			early := sh.revParse("a")
			sh.WriteFile("shared", "child").Run("create child -m child")
			sh.Checkout("main").WriteFile("shared", "trunk").Git("commit -m trunk")
			sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
			moved := sh.revParse("a")
			require.NotEqual(t, early, moved)
			switch change {
			case "created":
				sh.Git("branch keep a")
			case "deleted":
				sh.Git("branch -D unrelated")
			case "renamed":
				sh.Git("branch -m unrelated renamed")
			case "late":
				t.Setenv("STACKIT_TEST_ROOT", sh.Dir())
				afterGitAbort(t, `exec "$STACKIT_TEST_REAL_GIT" -C "$STACKIT_TEST_ROOT" branch -m unrelated renamed`)
			case "saved":
				sh.Git("rebase --abort").Git("switch -c saved").Git("commit --allow-empty -m later")
				unrelated = sh.revParse("saved")
			case "stacked":
				sh.Git("branch -D a")
				sh.RunExpectError("abort --force").OutputContains("branch a was deleted").OutputContains(moved)
				require.Empty(t, sh.Git("branch --list a").Output())
				sh.Git("branch a " + moved)
			}
			sh.Run("abort --force").OnBranch("main")
			require.Equal(t, early, sh.revParse("a"))
			switch change {
			case "created":
				require.Equal(t, moved, sh.revParse("keep"))
			case "saved":
				require.Equal(t, unrelated, sh.revParse("saved"))
			case "deleted", "renamed", "late":
				require.Empty(t, sh.Git("branch --list unrelated").Output())
				if change != "deleted" {
					require.Equal(t, unrelated, sh.revParse("renamed"))
				}
			}
		})
	}
}
