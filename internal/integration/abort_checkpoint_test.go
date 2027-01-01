package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

// Intervene after the real Git operation succeeds, before Stackit records HEAD.
func afterGitAbort(t *testing.T, action string) {
	t.Helper()
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	dir := t.TempDir()
	wrapper := `#!/bin/sh
"$STACKIT_TEST_REAL_GIT" "$@" || exit "$?"
case "$*" in
  *"rebase --abort") ` + action + ` ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "git"), []byte(wrapper), 0o700))
	t.Setenv("STACKIT_TEST_REAL_GIT", git)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAbortCheckpoint(t *testing.T) {
	for _, action := range []string{"interrupt", "detached", "commit", "reset", "delete", "pop"} {
		t.Run(action, func(t *testing.T) {
			sh := NewTestShellInProcess(t)
			sh.Git("config rebase.autoStash true")
			sh.WriteFile("draft", "base").WriteFile("shared", "base").Git("commit -m base")
			sh.WriteFile("early", "a").Run("create a -m a").Checkout("main")
			early := sh.revParse("a")
			sh.WriteFile("shared", "child").Run("create child -m child")
			child := sh.revParse("child")
			sh.Checkout("main").WriteFile("shared", "trunk").Git("commit -m trunk")
			sh.WriteUnstaged("draft", "my edits")
			sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
			moved := sh.revParse("a")
			require.NotEqual(t, early, moved)

			const abort = "abort --force"
			if action == "interrupt" || action == "detached" {
				afterGitAbort(t, "exit 1")
				sh.RunExpectError(abort).OutputContains("failed to abort rebase")
				state, err := config.GetContinuationState(sh.Dir())
				require.NoError(t, err)
				require.True(t, state.RollbackPending)
				require.NotNil(t, state.AbortRollback)
				require.Empty(t, state.AbortRollback.Head)
				require.Equal(t, child, sh.revParse("HEAD"))
			} else {
				sh.RunExpectError(abort).OutputContains("uncommitted changes").OnBranch("main")
				sh.Git("stash push")
			}

			var saved string
			switch action {
			case "detached", "commit":
				if action == "commit" {
					sh.Checkout("child").WriteFile("later", "user work")
				} else {
					sh.Git("add draft")
				}
				sh.Git("commit -m later")
				saved = sh.revParse("HEAD")
				if action == "commit" {
					sh.Checkout("main")
				}
				sh.RunExpectError(abort).OutputContains("changed since abort began")
				if action == "commit" {
					require.Equal(t, saved, sh.revParse("child"))
					sh.OnBranch("main").Git("tag keep child").Git("branch -f child " + child)
				} else {
					require.Equal(t, saved, sh.revParse("HEAD"))
					sh.Git("tag keep HEAD").Checkout("main")
				}
			case "delete":
				sh.Git("branch -D child").RunExpectError(abort).OutputContains("branch child was deleted").OutputContains(child)
				sh.HasBranches("a", "main").Git("branch child " + child)
			case "reset":
				sh.Git("branch -f child main").RunExpectError(abort).OutputContains("changed since abort began")
				require.Equal(t, sh.revParse("main"), sh.revParse("child"))
				sh.Git("branch -f child " + child)
			case "pop", "interrupt":
				if action == "pop" {
					sh.Git("stash pop")
				}
				sh.RunExpectError(abort).OutputContains("uncommitted changes")
				require.Equal(t, "my edits", sh.fileContent("draft"))
				sh.Git("stash push")
			}
			state, err := config.GetContinuationState(sh.Dir())
			require.NoError(t, err)
			require.True(t, state.RollbackPending)
			require.Equal(t, moved, sh.revParse("a"))
			sh.Run(abort).OnBranch("main")
			require.Equal(t, early, sh.revParse("a"))
			require.Equal(t, child, sh.revParse("child"))
			_, err = config.GetContinuationState(sh.Dir())
			require.EqualError(t, err, "no continuation state found")
			if saved != "" {
				require.Equal(t, saved, sh.revParse("keep"))
			}
			if action != "detached" {
				sh.Git("stash pop")
				require.Equal(t, "my edits", sh.fileContent("draft"))
			}
		})
	}
}
