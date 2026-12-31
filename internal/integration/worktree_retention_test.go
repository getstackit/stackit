package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Two consumers pin the same source. Only one can restack immediately.
func TestWorktreeRetention(t *testing.T) {
	t.Parallel()
	for _, rename := range []bool{false, true} {
		name := "original"
		if rename {
			name = "renamed"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.SetWorktreeBasePath(t.TempDir())
			sh.WriteFile("api.txt", "source").Run("create api -m api")
			consumer := func(worktree, branch string) *TestShell {
				t.Helper()
				sh.Run("wt create " + worktree + " --from api")
				wt := sh.InWorktree(sh.GetWorktreePath(worktree))
				wt.WriteFile(branch, branch).Run("create " + branch + " -m " + branch)
				return wt
			}
			web := consumer("web", "ui")
			docs := consumer("docs", "guide")
			old := web.Git("rev-parse HEAD").Output()
			web.WriteUnstaged("pending", "save")
			source := "api"
			if rename {
				sh.Run("rename server")
				source = "server"
			}
			checkBases := func(want ...string) {
				t.Helper()
				var list struct {
					Worktrees []struct {
						Dependency *struct{ Branch string }
					}
				}
				sh.Run("wt list --json")
				require.NoError(t, json.Unmarshal([]byte(sh.Output()), &list))
				var bases []string
				for _, wt := range list.Worktrees {
					if wt.Dependency != nil {
						bases = append(bases, wt.Dependency.Branch)
					}
				}
				require.ElementsMatch(t, want, bases)
			}
			checkBases(source, source)

			// Land locally and advance trunk to make a missed hold observable.
			sh.Git("checkout main").Git("merge --ff-only " + source)
			sh.SetPrState(source, "MERGED")
			sh.WriteFile("new", "on main").Git("commit -m advance")
			origin := filepath.Join(t.TempDir(), "origin.git")
			sh.Git("clone --bare --single-branch . '" + origin + "'").Git("remote add origin '" + origin + "'")
			sh.Run("sync --no-restack").HasBranches("main", source, "ui", "guide")
			sh.Run("restack --all-stacks")
			require.Equal(t, old, web.Git("rev-parse HEAD").Output())
			require.Equal(t, sh.Git("rev-parse main").Output(), docs.Git("rev-parse HEAD^").Output())
			sh.Run("sync --no-restack").HasBranches("main", source, "ui", "guide")
			checkBases(source)

			save := filepath.Join(web.Dir(), "pending")
			data, err := os.ReadFile(save)
			require.NoError(t, err)
			require.Equal(t, "save", string(data))
			require.NoError(t, os.Remove(save))
			web.Run("restack")
			checkBases()
			require.Equal(t, sh.Git("rev-parse main").Output(), web.Git("rev-parse HEAD^").Output())
			sh.Run("sync --no-restack").HasBranches("main", "ui", "guide")
		})
	}
}
