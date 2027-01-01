package integration

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

func TestAbortSubmodule(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"checkout drift", "staged gitlink", "tracked edit"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.Git("-c protocol.file.allow=always submodule add '" + sh.Dir() + "' nested")
			sh.WriteFile("shared", "base").Git("commit -m base")
			sh.WriteFile("shared", "child").Run("create child -m child")
			child := sh.revParse("child")
			sh.Checkout("main")
			sh.Git("-C nested -c user.name=Test -c user.email=test@example.org commit --allow-empty -m next")
			sh.Git("add nested").WriteFile("shared", "trunk").Git("commit -m trunk")
			main := sh.revParse("main")
			sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
			switch name {
			case "staged gitlink":
				sh.Git("rebase --abort").Git("add nested").Git("config diff.ignoreSubmodules all")
				sh.RunExpectError("abort --force").OutputContains("uncommitted changes")
				require.Equal(t, sh.revParse("main:nested"), sh.revParse(":nested"))
				sh.Git("restore --staged nested")
			case "tracked edit":
				sh.Git("rebase --abort").WriteUnstaged("shared", "draft")
				sh.RunExpectError("abort --force").OutputContains("uncommitted changes")
				require.Equal(t, "draft", sh.fileContent("shared"))
				sh.Git("stash push")
			}
			sh.Run("abort --force").OnBranch("main")
			require.Equal(t, main, sh.revParse("main"))
			require.Equal(t, child, sh.revParse("child"))
			require.Empty(t, sh.gitStatus())
		})
	}
}

func TestAbortAutoStash(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.Git("config rebase.autoStash true")
	sh.WriteFile("draft", "base").WriteFile("shared", "base").Git("commit -m base")
	sh.WriteFile("shared", "child").Run("create child -m child")
	sh.Checkout("main").WriteFile("shared", "trunk").Git("commit -m trunk")
	main, child := sh.revParse("main"), sh.revParse("child")
	sh.WriteUnstaged("draft", "my edits")
	sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
	sh.RunExpectError("abort --force").OutputContains("uncommitted changes").OnBranch("main")
	require.Equal(t, main, sh.revParse("main"))
	require.Equal(t, child, sh.revParse("child"))
	require.Equal(t, "my edits", sh.fileContent("draft"))
	state, err := config.GetContinuationState(sh.Dir())
	require.NoError(t, err)
	require.True(t, state.RollbackPending)
	sh.Git("stash push").Run("abort --force").OnBranch("main").Git("stash pop")
	require.Equal(t, "my edits", sh.fileContent("draft"))
}
