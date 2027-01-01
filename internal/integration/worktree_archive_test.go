package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorktreeArchive(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.Run("wt run --name park -- true")
	p := sh.GetWorktreePath("park")
	w := sh.InWorktree(p)
	w.WriteFile(".gitignore", "ignored\n").WriteFile("a", "base").Run("create branch -m base")
	w.WriteFile("a", "staged").WriteUnstaged("a", "working").WriteUnstaged("new", "secret\x00bytes").WriteUnstaged("ignored", "cache")
	before := w.Git("status --porcelain").Output()
	refs := sh.Git("show-ref").Output()
	sh.Run("wt archive park --json")
	require.True(t, json.Valid([]byte(sh.Output())), sh.Output())
	a := filepath.Join(p, "a")
	require.NoFileExists(t, a)
	require.NoFileExists(t, filepath.Join(p, "new"))
	require.FileExists(t, filepath.Join(p, "ignored"))
	sh.Run("wt list --archived").OutputContains("park").OutputContains("archived")
	sh.RunExpectError("wt claim park")
	sh.RunExpectError("wt detach park --force")
	sh.Run("wt prune")
	w.WriteUnstaged("a", "new edit")
	sh.RunExpectError("wt restore park").OutputContains("overwrite")
	data, err := os.ReadFile(a)
	require.NoError(t, err)
	require.Equal(t, "new edit", string(data))
	require.NoError(t, os.Remove(a))
	sh.Run("wt restore park")
	require.Equal(t, refs, sh.Git("show-ref").Output())
	require.Equal(t, before, w.Git("status --porcelain").Output())
	require.Equal(t, "staged", w.Git("show :a").Output())
	for name, want := range map[string]string{"a": "working", "new": "secret\x00bytes", "ignored": "cache"} {
		data, err := os.ReadFile(filepath.Join(p, name))
		require.NoError(t, err)
		require.Equal(t, want, string(data))
	}
	sh.Run("wt list").OutputContains("exited 0")
}

func TestWorktreeArchiveGuards(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	cmd, writer, p := startWorktreeSession(t, sh)
	sh.RunExpectError("wt archive demo").OutputContains("active")
	require.NoError(t, writer.Close())
	require.NoError(t, cmd.Wait())
	w := sh.InWorktree(p)
	w.WriteUnstaged("todo", "valuable")
	marker := filepath.Join(strings.TrimSpace(w.Git("rev-parse --absolute-git-dir").Output()), "CHERRY_PICK_HEAD")
	require.NoError(t, os.WriteFile(marker, []byte("pending"), 0600))
	sh.RunExpectError("wt archive demo").OutputContains("cherry-pick")
	require.NoError(t, os.Remove(marker))
	require.NoError(t, os.Symlink("todo", filepath.Join(p, "link")))
	sh.RunExpectError("wt archive demo").OutputContains("unsupported")
	require.FileExists(t, filepath.Join(p, "todo"))
}

// Recreate the state after unpack and unlock, before removing the ZIP.
func TestWorktreeRestoreRetry(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create retry")
	path := sh.GetWorktreePath("retry")
	w := sh.InWorktree(path)
	w.WriteUnstaged("pending", "original")
	sh.Run("wt archive retry")
	w.WriteUnstaged("pending", "original")
	sh.Git("worktree unlock " + path)

	// Another owner may have locked the worktree before the retry.
	sh.Git("worktree lock --reason maintenance " + path)
	sh.RunExpectError("wt restore retry").OutputContains("lock changed")
	sh.Run("wt list --archived").OutputContains("retry")
	sh.Git("worktree unlock " + path)

	// A missing lock must not bypass the content check.
	w.WriteUnstaged("pending", "new edit")
	sh.RunExpectError("wt restore retry").OutputContains("overwrite")
	w.WriteUnstaged("pending", "original")
	sh.Run("wt restore retry")
	sh.Run("wt list --archived").OutputNotContains("retry")
	data, err := os.ReadFile(filepath.Join(path, "pending"))
	require.NoError(t, err)
	require.Equal(t, "original", string(data))
	sh.Git("worktree lock " + path).Git("worktree unlock " + path)
}

func TestArchivedWorktreeRestackGuidance(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create park")
	w := sh.InWorktree(sh.GetWorktreePath("park"))
	w.WriteFile("tracked", "base").Run("create feature -m feature")
	w.WriteUnstaged("tracked", "pending")
	tip := w.Git("rev-parse HEAD").Output()
	sh.Run("wt archive park")
	for _, command := range []string{"restack --all-stacks", "restack --all-stacks --json", "sync --restack --all-stacks", "sync --dry-run --restack --all-stacks"} {
		sh.Run(command).OutputContains("archived").OutputNotContains("uncommitted changes").
			OutputNotContains("dirty worktree").OutputNotContains("Commit or stash").OutputNotContains("commit or stash")
		if command == "restack --all-stacks" || command == "sync --restack --all-stacks" {
			sh.OutputContains("st worktree restore -- park")
		}
	}
	require.Equal(t, tip, w.Git("rev-parse HEAD").Output())
	sh.Run("worktree restore -- park")
	data, err := os.ReadFile(filepath.Join(w.Dir(), "tracked"))
	require.NoError(t, err)
	require.Equal(t, "pending", string(data))
}

func TestWorktreePartialRestore(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create partial")
	path := sh.GetWorktreePath("partial")
	w := sh.InWorktree(path)
	w.WriteUnstaged("a", "first").WriteUnstaged("b", "second")
	before := w.Git("status --porcelain").Output()
	sh.Run("wt archive partial")
	// Simulate interruption after one file, then a save before retry.
	w.WriteUnstaged("a", "first").WriteUnstaged("b", "draft")
	sh.RunExpectError("wt restore partial").OutputContains("overwrite")
	sh.Run("wt list --archived").OutputContains("partial")
	check := func(name, want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(path, name))
		require.NoError(t, err)
		require.Equal(t, want, string(data))
	}
	check("a", "first")
	check("b", "draft")
	require.NoError(t, os.Remove(filepath.Join(path, "b")))
	sh.Run("wt restore partial")
	check("a", "first")
	check("b", "second")
	require.Equal(t, before, w.Git("status --porcelain").Output())
	sh.Run("wt list --archived").OutputNotContains("partial")
}
