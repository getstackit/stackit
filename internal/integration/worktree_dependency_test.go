package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorktreeBaseRemoval(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("foundation", "base").Run("create foundation -m foundation")
	sh.WriteFile("server", "api").Run("create server -m server")
	sh.Run("wt create web --from server")
	check := func(command, current string) {
		t.Helper()
		before := sh.Git("show-ref --heads").Output()
		sh.RunExpectError(command).OutputContains("depend on it")
		sh.OnBranch(current)
		require.Equal(t, before, sh.Git("show-ref --heads").Output())
		require.Empty(t, sh.Git("status --porcelain").Output())
	}
	check("pop", "server")
	check("fold", "server")
	check("untrack foundation --force", "server")
	sh.WriteFile("endpoint", "new").Run("create endpoint -m endpoint")
	check("fold --keep", "endpoint")
}

func TestDependentWorktree(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir())
	sh.Run("wt create api")
	api := sh.InWorktree(sh.GetWorktreePath("api"))
	api.WriteFile("api.txt", "original").Run("create server -m server")
	sh.Run("wt create web --from server")
	web := sh.InWorktree(sh.GetWorktreePath("web"))
	web.WriteFile("ui.txt", "frontend").Run("create ui -m ui")
	old := web.Git("rev-parse HEAD").Output()
	api.WriteFile("api.txt", "amended").Run("modify")
	require.Equal(t, old, web.Git("rev-parse HEAD").Output())
	api.RunExpectError("delete server --force").OutputContains("depend on it")
	web.WriteUnstaged("pending.txt", "local change")
	sh.Run("restack --all-stacks")
	require.Equal(t, old, web.Git("rev-parse HEAD").Output())
	require.NoError(t, os.Remove(filepath.Join(web.Dir(), "pending.txt")))
	web.Run("restack")
	check := func(parent, content string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(web.Dir(), "api.txt"))
		require.NoError(t, err)
		require.Equal(t, content, string(data))
		require.Equal(t, "1", strings.TrimSpace(web.Git("rev-list --count "+parent+"..HEAD").Output()))
		require.Equal(t, web.Git("rev-parse "+parent).Output(), web.Git("rev-parse HEAD^").Output())
		web.OnBranch("ui")
	}
	check("server", "amended")
	api.Run("rename backend")
	api.WriteFile("api.txt", "advanced").Git("commit -m advanced")
	web.Run("restack")
	check("backend", "advanced")
	sh.Run("wt run --name tests --from ui -- /bin/sh -c 'test -f ui.txt'")
	sh.Run("wt create docs --from backend")
	SimulateMerge(sh, "backend")
	web.Run("restack")
	check("main", "advanced")
	sh.RunExpectError("wt create broken --from missing")
}
