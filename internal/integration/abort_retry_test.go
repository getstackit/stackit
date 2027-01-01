package integration

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

func TestAbortRetryPreservesNewCommit(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"main", "child", "detached", "new branch", "stashed", "legacy pending"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.Git("config rebase.autoStash true")
			sh.WriteFile("draft", "base").WriteFile("shared", "base").Git("commit -m base")
			sh.WriteFile("early", "a").Run("create a -m a").Checkout("main")
			early := sh.revParse("a")
			sh.WriteFile("shared", "child").Run("create child -m child")
			sh.Checkout("main").WriteFile("shared", "trunk").Git("commit -m trunk")
			sh.WriteUnstaged("draft", "my edits")
			sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
			moved := sh.revParse("a")
			require.NotEqual(t, early, moved)
			sh.RunExpectError("abort --force").OutputContains("uncommitted changes").OnBranch("main")
			switch target {
			case "stashed":
				sh.Git("stash push").Run("abort --force").OnBranch("main").Git("stash pop")
				require.Equal(t, early, sh.revParse("a"))
				require.Equal(t, "my edits", sh.fileContent("draft"))
				return
			case "legacy pending":
				state, err := config.GetContinuationState(sh.Dir())
				require.NoError(t, err)
				state.AbortRollback = nil
				require.NoError(t, config.PersistContinuationState(sh.Dir(), state))
			case "child":
				sh.Checkout("child")
			case "detached":
				sh.Git("switch --detach")
			case "new branch":
				sh.Git("switch -c later")
			}
			sh.Git("add draft").Git("commit -m saved-draft")
			saved := sh.revParse("HEAD")
			if target == "new branch" {
				sh.Run("abort --force").OnBranch("main")
				require.Equal(t, early, sh.revParse("a"))
				require.Equal(t, saved, sh.revParse("later"))
				require.Equal(t, "my edits", sh.Git("show later:draft").Output())
				return
			}
			sh.RunExpectError("abort --force").OutputContains("changed since abort began")
			require.Equal(t, saved, sh.revParse("HEAD"))
			require.Equal(t, moved, sh.revParse("a"))
			require.Equal(t, "my edits", sh.fileContent("draft"))
		})
	}
}

// Git can return to an attached branch when it unwinds a native rebase.
// Snapshot restoration would hard-reset the drafts Git just brought back.
func TestAbortPreservesRestoredAutostashOnOriginalBranch(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.Git("config rebase.autoStash true")
	sh.WriteFile("draft", "base").WriteFile("shared", "base").Git("commit -m base")
	sh.WriteFile("shared", "child").Run("create child -m child")
	sh.Checkout("main").WriteFile("shared", "trunk").Git("commit -m trunk")
	sh.WriteUnstaged("draft", "my edits")
	sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
	sh.Git("rebase --abort").Checkout("main")

	// Resume with a native rebase from the original branch, so Git
	// reattaches HEAD to it when unwinding this conflict.
	cmd := exec.CommandContext(t.Context(), "git", "rebase", "child")
	cmd.Dir = sh.Dir()
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "CONFLICT")

	sh.RunExpectError("abort --force").OutputContains("uncommitted changes").OnBranch("main")
	require.Equal(t, "my edits", sh.fileContent("draft"))
	sh.Git("stash push").Run("abort --force").OnBranch("main").Git("stash pop")
	require.Equal(t, "my edits", sh.fileContent("draft"))
}
