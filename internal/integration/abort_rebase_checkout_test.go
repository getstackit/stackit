package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

func TestRestoreWithSubmoduleFiles(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"abort", "undo"} {
		for _, kind := range []string{"untracked", "ignored edits", "tracked edits"} {
			t.Run(command+"/"+kind, func(t *testing.T) {
				t.Parallel()
				sh := NewTestShellInProcess(t)
				sh.WriteFile("shared", "base").Git("commit -m base")
				sh.Git("-c protocol.file.allow=always submodule add '" + sh.Dir() + "' nested").Git("commit -m nested")
				sh.WriteFile("shared", "child").Run("create child -m child")
				restore := "undo --yes"
				if command == "abort" {
					sh.Checkout("main").WriteFile("shared", "trunk").Git("commit -m trunk")
					sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
					restore = "abort --force"
				}

				path := "nested/shared"
				switch kind {
				case "untracked":
					// An explicit ignore=none can expose nested untracked files even with -uno.
					sh.Git("config submodule.nested.ignore none")
					path = "nested/build.log"
				case "ignored edits":
					sh.Git("config submodule.nested.ignore dirty")
				}
				sh.WriteUnstaged(path, "keep me")
				if kind == "tracked edits" {
					sh.RunExpectError(restore).OutputContains("uncommitted changes")
				} else {
					sh.Run(restore).OnBranch("main")
				}
				require.Equal(t, "keep me", sh.fileContent(path))
			})
		}
	}
}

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

// The occupied case changes PATH to insert a worktree after Git unwinds.
func TestAbortAutoStash(t *testing.T) {
	for _, name := range []string{"safe", "occupied"} {
		t.Run(name, func(t *testing.T) {
			sh := NewTestShellInProcess(t)
			sh.Git("config rebase.autoStash true")
			sh.WriteFile("draft", "base").WriteFile("shared", "base").Git("commit -m base")
			sh.WriteFile("shared", "child").Run("create child -m child")
			sh.Checkout("main").WriteFile("shared", "trunk").Git("commit -m trunk")
			main, child := sh.revParse("main"), sh.revParse("child")
			sh.WriteUnstaged("draft", "my edits")
			sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
			other := filepath.Join(t.TempDir(), "other")
			if name == "occupied" {
				git, err := exec.LookPath("git")
				require.NoError(t, err)
				wrapperDir := t.TempDir()
				wrapper := `#!/bin/sh
case "$*" in
  *"rebase --abort")
    "$STACKIT_TEST_REAL_GIT" "$@" || exit "$?"
    exec "$STACKIT_TEST_REAL_GIT" worktree add "$STACKIT_TEST_OTHER_WORKTREE" main
    ;;
esac
exec "$STACKIT_TEST_REAL_GIT" "$@"
`
				require.NoError(t, os.WriteFile(filepath.Join(wrapperDir, "git"), []byte(wrapper), 0o700))
				t.Setenv("STACKIT_TEST_REAL_GIT", git)
				t.Setenv("STACKIT_TEST_OTHER_WORKTREE", other)
				t.Setenv("PATH", wrapperDir+string(os.PathListSeparator)+os.Getenv("PATH"))
				sh.RunExpectError("abort --force").OutputContains("uncommitted changes").
					OutputContains("could not return to main without overwriting work")
				require.Equal(t, "HEAD", strings.TrimSpace(sh.Git("rev-parse --abbrev-ref HEAD").Output()))
			} else {
				sh.RunExpectError("abort --force").OutputContains("uncommitted changes").OnBranch("main")
			}
			require.Equal(t, main, sh.revParse("main"))
			require.Equal(t, child, sh.revParse("child"))
			require.Equal(t, "my edits", sh.fileContent("draft"))
			state, err := config.GetContinuationState(sh.Dir())
			require.NoError(t, err)
			require.True(t, state.RollbackPending)

			sh.Git("stash push")
			if name == "occupied" {
				sh.Git("worktree remove '" + other + "'")
			}
			sh.Run("abort --force").OnBranch("main").Git("stash pop")
			_, err = config.GetContinuationState(sh.Dir())
			require.EqualError(t, err, "no continuation state found")
			require.Equal(t, "my edits", sh.fileContent("draft"))
		})
	}
}
