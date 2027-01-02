package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAbsorbPreservesIgnoredFilesDuringReplay(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"parent", "intermediate commit"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			if source == "parent" {
				sh.WriteFile("local.txt", "shared\n").
					Git("commit -m shared").
					WriteFile(".gitignore", "local.txt\n")
			} else {
				sh.WriteFile(".gitignore", "local.txt\n").
					Git("commit -m ignored").
					WriteUnstaged("local.txt", "shared\n").
					Git("add -f local.txt").
					Run("create topic -m shared")
			}
			sh.Git("rm local.txt").WriteFile("source.txt", "before\n")
			if source == "parent" {
				sh.Run("create topic -m local")
			} else {
				sh.Git("commit -m local")
			}
			sh.WriteUnstaged("local.txt", "notes\n").
				WriteFile("source.txt", "after\n").
				Run("absorb --force --into topic")
			require.Equal(t, "after\n", sh.Git("show topic:source.txt").Output())
			data, err := os.ReadFile(filepath.Join(sh.scene.Dir, "local.txt"))
			require.NoError(t, err)
			require.Equal(t, "notes\n", string(data))
			require.Empty(t, sh.gitStatus())
			require.NotContains(t, sh.Git("worktree list --porcelain").Output(), "stackit-absorb-")
		})
	}
}

func TestAbsorbRefusesIgnoredFileAtDestination(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.WriteFile(".gitignore", "local.txt\n").
		Run("create parent -m 'Ignore local file'").
		Git("rm .gitignore").
		Run("create child -m 'Track new files'")
	other := filepath.Join(t.TempDir(), "other")
	sh.Git("worktree add " + other + " parent")
	path := filepath.Join(other, "local.txt")
	require.NoError(t, os.WriteFile(path, []byte("notes\n"), 0600))
	refs := sh.Git("show-ref --heads").Output()
	sh.WriteFile("local.txt", "incoming\n").
		RunExpectError("absorb --force --into parent").
		OutputContains("ignored file")
	require.Equal(t, refs, sh.Git("show-ref --heads").Output())
	require.Equal(t, "incoming\n", sh.Git("show :local.txt").Output())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "notes\n", string(data))
}
