package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIgnoredCheckoutPaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, local, incoming string
	}{
		{"same", "cache", "cache"},
		{"incoming_file", "cache/draft", "cache"},
		{"incoming_directory", "cache", "cache/new"},
		{"coexist", "cache/draft", "cache/new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile(".gitignore", "cache\n").Git("commit -m ignore")
			sh.WriteFile("topic", "work").Run("create topic -m work")
			orig := sh.revParse("topic")
			sh.Checkout("main")
			writeLocalPath(t, sh, tc.incoming, "upstream")
			sh.Git("add -f " + tc.incoming).Git("commit -m upstream").Checkout("topic")
			writeLocalPath(t, sh, tc.local, "notes")
			sh.Run("restack")
			if tc.name == "coexist" {
				require.Equal(t, sh.revParse("main"), sh.revParse("topic^"))
			} else {
				require.Equal(t, orig, sh.revParse("topic"))
			}
			require.Equal(t, "notes", sh.fileContent(tc.local))
		})
	}
}

func writeLocalPath(t *testing.T, sh *TestShell, name, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(sh.scene.Dir, name)), 0750))
	sh.WriteUnstaged(name, content)
}

func TestIgnoredSyncTrunk(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.WriteFile(".gitignore", "cache\n").Git("commit -m ignore").Git("push origin main")
	base := sh.revParse("main")
	sh.WriteUnstaged("cache", "upstream").Git("add -f cache").Git("commit -m upstream").
		Git("push origin main").Git("reset --hard " + base)
	writeLocalPath(t, sh, "cache/draft", "notes")
	sh.Run("sync --force")
	require.Equal(t, base, sh.revParse("main"))
	require.Equal(t, "notes", sh.fileContent("cache/draft"))
}

func TestIgnoredSiblingCheckout(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"plain", "managed"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile(".gitignore", "cache\n").Git("commit -m ignore")
			var holder *TestShell
			branch := "topic"
			if kind == "managed" {
				sh.SetWorktreeBasePath(t.TempDir()).Run("worktree create feature")
				holder = sh.InWorktree(sh.GetWorktreePath("feature"))
				branch = findWorktreeAnchor(t, sh)
			} else {
				path := t.TempDir()
				sh.WriteFile("topic", "work").Run("create topic -m work").Checkout("main").Git("worktree add " + path + " topic")
				holder = sh.InWorktree(path)
			}
			orig := sh.revParse(branch)
			holder.WriteUnstaged("cache", "notes")
			sh.WriteUnstaged("cache", "upstream").Git("add -f cache").Git("commit -m upstream").Run("restack --all-stacks")
			require.Equal(t, orig, sh.revParse(branch))
			require.Equal(t, "notes", holder.fileContent("cache"))
		})
	}
}

// A file can appear in another checkout while the user is resolving a
// conflict. Continue must retain the resolution and report the held reset.
func TestContinueWithIgnoredSiblingFile(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.WriteFile(".gitignore", "cache\n").WriteFile("common", "base").Run("create a -m a").
		WriteFile("common", "child").Run("create b -m b").Checkout("a")
	path := t.TempDir()
	sh.Git("worktree add " + path + " b")
	wt := sh.InWorktree(path)
	sh.WriteFile("common", "parent").WriteUnstaged("cache", "upstream").Git("add -f cache").
		Git("commit --amend --no-edit").RunExpectError("restack --upstack").OutputContains("conflict")
	wt.WriteUnstaged("cache", "notes")
	sh.WriteFile("common", "resolved").Run("continue").OutputContains(path).OutputContains("untracked file")
	require.Equal(t, "notes", wt.fileContent("cache"))
	require.Equal(t, "resolved", sh.Git("show b:common").Output())
}
