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
				sh.Run(restore).OnBranch("main")
				require.Equal(t, "keep me", sh.fileContent(path))
			})
		}
	}
}

// Exercise an edit made by another Git process after Git unwinds the conflict
// and before Stackit checks whether it can restore the snapshot.
func TestRestoreWithLateSubmoduleEdits(t *testing.T) {
	for _, command := range []string{"abort", "undo"} {
		for _, kind := range []string{"tracked edit", "staged gitlink", "untracked", "checkout drift", "ignored edit", "drift with output"} {
			t.Run(command+"/"+kind, func(t *testing.T) {
				sh := NewTestShellInProcess(t)
				sh.WriteFile("shared", "base").Git("commit -m base")
				sh.Git("-c protocol.file.allow=always submodule add '" + sh.Dir() + "' nested").Git("commit -m nested")
				sh.WriteFile("shared", "child").Run("create child -m child")
				sh.Checkout("main").WriteFile("shared", "trunk").Git("commit -m trunk")
				main, child := sh.revParse("main"), sh.revParse("child")
				sh.RunExpectError("restack --all-stacks").OutputContains("conflict")

				switch kind {
				case "ignored edit":
					sh.Git("config submodule.nested.ignore dirty")
				case "untracked", "drift with output":
					sh.Git("config submodule.nested.ignore none")
				case "staged gitlink":
					sh.Git("config submodule.nested.ignore all")
				}
				git, err := exec.LookPath("git")
				require.NoError(t, err)
				wrapperDir := t.TempDir()
				wrapper := `#!/bin/sh
case "$*" in
  *"rebase --abort")
    "$STACKIT_TEST_REAL_GIT" "$@" || exit "$?"
    cd "$STACKIT_TEST_SUBMODULE_ROOT" || exit "$?"
    case "$STACKIT_TEST_SUBMODULE_EDIT" in
      "staged gitlink"|"checkout drift"|"drift with output")
        "$STACKIT_TEST_REAL_GIT" -C nested -c user.name=Test -c user.email=test@example.org commit --allow-empty -m next || exit "$?"
        ;;
    esac
    case "$STACKIT_TEST_SUBMODULE_EDIT" in
      "tracked edit"|"ignored edit") printf '%s' draft > nested/shared ;;
      "untracked"|"drift with output") printf '%s' output > nested/build.log ;;
      "staged gitlink") "$STACKIT_TEST_REAL_GIT" add nested ;;
    esac
    exit "$?"
    ;;
esac
exec "$STACKIT_TEST_REAL_GIT" "$@"
`
				require.NoError(t, os.WriteFile(filepath.Join(wrapperDir, "git"), []byte(wrapper), 0o700))
				t.Setenv("STACKIT_TEST_REAL_GIT", git)
				t.Setenv("STACKIT_TEST_SUBMODULE_ROOT", sh.Dir())
				t.Setenv("STACKIT_TEST_SUBMODULE_EDIT", kind)
				t.Setenv("PATH", wrapperDir+string(os.PathListSeparator)+os.Getenv("PATH"))

				restore := "abort --force"
				if command == "undo" {
					restore = "undo --yes"
				}
				if kind == "staged gitlink" {
					sh.RunExpectError(restore).OutputContains("uncommitted changes")
					require.Equal(t, main, sh.revParse("main"))
					require.Equal(t, child, sh.revParse("child"))
					require.NotEqual(t, sh.revParse("HEAD:nested"), sh.revParse(":nested"))
					require.Equal(t, strings.TrimSpace(sh.Git("-C nested rev-parse HEAD").Output()), sh.revParse(":nested"))
					sh.Git("restore --staged nested")
				}

				sh.Run(restore).OnBranch("main")
				require.Equal(t, main, sh.revParse("main"))
				require.Equal(t, child, sh.revParse("child"))
				require.Equal(t, sh.revParse("HEAD:nested"), sh.revParse(":nested"))
				switch kind {
				case "tracked edit", "ignored edit":
					require.Equal(t, "draft", sh.fileContent("nested/shared"))
				case "untracked", "drift with output":
					require.Equal(t, "output", sh.fileContent("nested/build.log"))
				}
				if kind == "checkout drift" || kind == "drift with output" || kind == "staged gitlink" {
					require.Equal(t, "next", strings.TrimSpace(sh.Git("-C nested log -1 --format=%s").Output()))
					require.NotEqual(t, sh.revParse(":nested"), strings.TrimSpace(sh.Git("-C nested rev-parse HEAD").Output()))
				}
			})
		}
	}
}

// The superproject has a different gitlink on each side of the conflict.
// Neither Git's own abort nor the subsequent restore may reset the nested repo.
func TestRestorePreservesNestedIndex(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"abort", "undo"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("shared", "base").Git("commit -m base")
			sh.Git("-c protocol.file.allow=always submodule add '" + sh.Dir() + "' nested").Git("commit -m nested")
			sh.WriteFile("early", "a").Run("create a -m a").Checkout("main")
			early := sh.revParse("a")
			sh.WriteFile("shared", "child").Run("create child -m child").Checkout("main")
			sh.Git("-C nested -c user.name=Test -c user.email=test@example.org commit --allow-empty -m next")
			sh.Git("add nested").WriteFile("shared", "trunk").Git("commit -m trunk")
			sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
			require.NotEqual(t, early, sh.revParse("a"))
			sh.Git("config submodule.recurse true")
			sh.WriteUnstaged("nested/shared", "staged").Git("-C nested add shared")
			sh.WriteUnstaged("nested/shared", "unstaged")
			head := sh.Git("-C nested rev-parse HEAD").Output()
			if command == "abort" {
				sh.Run("abort --force")
			} else {
				sh.Run("undo --yes")
			}
			sh.OnBranch("main")
			require.Equal(t, early, sh.revParse("a"))
			require.Equal(t, head, sh.Git("-C nested rev-parse HEAD").Output())
			require.Equal(t, "staged", sh.Git("-C nested show :shared").Output())
			require.Equal(t, "unstaged", sh.fileContent("nested/shared"))
		})
	}
}

func TestUndoNestedHardReset(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.WriteFile("shared", "base").Git("commit -m base")
	sh.Git("-c protocol.file.allow=always submodule add '" + sh.Dir() + "' nested")
	sh.Run("create child -m child")
	before := sh.revParse("child")
	sh.Git("-C nested -c user.name=Test -c user.email=test@example.org commit --allow-empty -m next")
	sh.Git("add nested").Run("modify -m bump")
	require.NotEqual(t, before, sh.revParse("child"))
	head := sh.Git("-C nested rev-parse HEAD").Output()
	sh.Git("config submodule.recurse true").WriteUnstaged("nested/shared", "draft")
	sh.Run("undo --yes").OnBranch("child")
	require.Equal(t, before, sh.revParse("child"))
	require.Equal(t, head, sh.Git("-C nested rev-parse HEAD").Output())
	require.Equal(t, "draft", sh.fileContent("nested/shared"))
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
