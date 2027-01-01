package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

func TestAbortRestackedWorktree(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"clean", "edit", "commit", "metadata", "legacy", "collision"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("shared", "base").WriteFile("removed", "original").Run("create a -m a")
			sh.WriteFile("other", "b").Run("create b -m b")
			sh.WriteFile("shared", "c").Run("create c -m c")
			before := sh.revParse("b")
			path := t.TempDir()
			sh.Checkout("a").Git("worktree add " + path + " b")
			wt := sh.InWorktree(path)
			sh.WriteFile("shared", "conflict").Git("rm removed").Git("commit --amend --no-edit")
			sh.RunExpectError("restack --upstack").OutputContains("conflict")
			require.NotEqual(t, before, sh.revParse("b"))
			require.Empty(t, wt.gitStatus())
			switch change {
			case "legacy":
				state, err := config.GetContinuationState(sh.Dir())
				require.NoError(t, err)
				state.RestackMoves = nil
				require.NoError(t, config.PersistContinuationState(sh.Dir(), state))
			case "edit":
				wt.WriteUnstaged("other", "draft")
			case "commit":
				wt.Git("commit --allow-empty -m later")
			case "metadata":
				wt.Git("update-ref -d refs/stackit/metadata/b")
			case "collision":
				wt.WriteUnstaged("removed", "draft")
			}
			if change != "clean" {
				tip, status := sh.revParse("b"), wt.gitStatus()
				sh.RunExpectError("abort --force").OutputContains("stackit continue")
				require.DirExists(t, filepath.Join(sh.Dir(), ".git", "rebase-merge"))
				state, err := config.GetContinuationState(sh.Dir())
				require.NoError(t, err)
				require.False(t, state.RollbackPending)
				require.Equal(t, tip, sh.revParse("b"))
				require.Equal(t, status, wt.gitStatus())
				if change != "collision" {
					return
				}
				require.Equal(t, "draft", wt.fileContent("removed"))
				require.NoError(t, os.Remove(filepath.Join(path, "removed")))
			}
			sh.Run("abort --force").OnBranch("a")
			require.Equal(t, before, sh.revParse("b"))
			require.Empty(t, wt.gitStatus())
			require.Equal(t, "original", wt.fileContent("removed"))
		})
	}
}

func TestAbortAfterContinueInSibling(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"clean", "edit", "metadata", "commit"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("first", "base").WriteFile("second", "base").Run("create a -m a")
			sh.WriteFile("first", "b").Run("create b -m b")
			sh.WriteFile("second", "c").Run("create c -m c")
			before, meta := sh.revParse("b"), sh.revParse("refs/stackit/metadata/b")
			path := t.TempDir()
			sh.Checkout("a").Git("worktree add " + path + " b")
			wt := sh.InWorktree(path)
			sh.WriteFile("first", "a").WriteFile("second", "a").Git("commit --amend --no-edit")
			sh.RunExpectError("restack --upstack").OutputContains("conflict")
			sh.WriteFile("first", "resolved").RunExpectError("continue").OutputContains("conflict")
			require.Equal(t, "resolved", wt.fileContent("first"))
			require.Empty(t, wt.gitStatus())
			switch change {
			case "edit":
				wt.WriteUnstaged("first", "draft")
			case "metadata":
				wt.Git("update-ref -d refs/stackit/metadata/b")
			case "commit":
				wt.Git("commit --allow-empty -m later")
			}
			if change != "clean" {
				tip, status := sh.revParse("b"), wt.gitStatus()
				sh.RunExpectError("abort --force").OutputContains("stackit continue")
				require.DirExists(t, filepath.Join(sh.Dir(), ".git", "rebase-merge"))
				require.Equal(t, tip, sh.revParse("b"))
				require.Equal(t, status, wt.gitStatus())
				return
			}
			sh.Run("abort --force").OnBranch("a")
			require.Equal(t, before, sh.revParse("b"))
			require.Equal(t, meta, sh.revParse("refs/stackit/metadata/b"))
			require.Equal(t, "b", wt.fileContent("first"))
			require.Empty(t, wt.gitStatus())
		})
	}
}

func TestAbortAfterContinueHeldSibling(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"unchanged", "restaged", "edited", "commit", "switched"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("first", "base").WriteFile("second", "base").Run("create a -m a")
			sh.WriteFile("first", "b").Run("create b -m b")
			sh.WriteFile("second", "c").Run("create c -m c")
			before, meta := sh.revParse("b"), sh.revParse("refs/stackit/metadata/b")
			path := t.TempDir()
			sh.Checkout("a").Git("worktree add " + path + " b")
			wt := sh.InWorktree(path)
			sh.WriteFile("first", "a").WriteFile("second", "a").Git("commit --amend --no-edit")
			sh.RunExpectError("restack --upstack").OutputContains("conflict")
			wt.WriteFile("first", "staged").WriteUnstaged("first", "draft").WriteUnstaged("note", "private")
			status := wt.gitStatus()
			sh.WriteFile("first", "resolved").RunExpectError("continue").OutputContains("conflict")
			require.NotEqual(t, before, sh.revParse("b"))
			switch change {
			case "restaged":
				wt.Git("add first")
			case "switched":
				wt.Git("checkout --detach HEAD")
			case "edited":
				wt.WriteUnstaged("first", "later")
			case "commit":
				wt.Git("commit -m later")
			}
			if change != "unchanged" {
				tip, pending := sh.revParse("b"), wt.gitStatus()
				sh.RunExpectError("abort --force").OutputContains("stackit continue")
				require.DirExists(t, filepath.Join(sh.Dir(), ".git", "rebase-merge"))
				require.Equal(t, tip, sh.revParse("b"))
				require.Equal(t, pending, wt.gitStatus())
				return
			}
			sh.Run("abort --force").OnBranch("a")
			require.Equal(t, before, sh.revParse("b"))
			require.Equal(t, meta, sh.revParse("refs/stackit/metadata/b"))
			require.Equal(t, status, wt.gitStatus())
			require.Equal(t, "staged", wt.Git("show :first").Output())
			require.Equal(t, "draft", wt.fileContent("first"))
			require.Equal(t, "private", wt.fileContent("note"))
		})
	}
}

func TestAbortEarlierWorktreeGroup(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.WriteFile("a", "first").Run("create a -m first").Checkout("main")
	sh.WriteFile("shared", "second").Run("create z -m second").Checkout("main")
	path := t.TempDir()
	sh.Git("worktree add " + path + " a")
	wt := sh.InWorktree(path)
	before := sh.revParse("a")
	sh.WriteFile("shared", "conflict").Git("commit -m trunk")
	sh.RunExpectError("restack --all-stacks").OutputContains("conflict")
	require.NotEqual(t, before, sh.revParse("a"))
	sh.Run("abort --force").OnBranch("main")
	require.Equal(t, before, sh.revParse("a"))
	require.Empty(t, wt.gitStatus())
}
