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

// A staged deletion changes which paths Git considers ignored. Restoring
// the old tree to start the rewrite can replace a file or an entire folder
// even though neither appears among the untracked paths captured for undo.
func TestAbsorbIgnoredBeforeSave(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, original, ignored string
	}{
		{"directory", "local", "local/draft"},
		{"file", "local/draft", "local"},
		{"exact", "local", "local"},
		{"unrelated", "local/shared", "local/draft"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			original := filepath.Join(sh.scene.Dir, tc.original)
			ignored := filepath.Join(sh.scene.Dir, tc.ignored)
			require.NoError(t, os.MkdirAll(filepath.Dir(original), 0750))
			sh.WriteFile(tc.original, "shared\n").
				WriteFile(".gitignore", "local\n").
				Git("commit -m shared").
				WriteFile("source.txt", "before\n").
				Run("create topic -m topic").
				Git("rm " + tc.original)
			require.NoError(t, os.MkdirAll(filepath.Dir(ignored), 0750))
			sh.WriteUnstaged(tc.ignored, "notes\n").
				Git("check-ignore "+tc.ignored).
				WriteUnstaged("untracked.txt", "keep\n").
				WriteFile("source.txt", "after\n")
			if tc.name == "unrelated" {
				sh.Run("absorb --force --into topic")
				require.Equal(t, "after\n", sh.Git("show HEAD:source.txt").Output())
				require.Equal(t, tc.original+"\n", sh.Git("diff --cached --name-only").Output())
			} else {
				before := sh.Git("rev-parse HEAD").Output()
				index := sh.Git("write-tree").Output()
				sh.RunExpectError("absorb --force --into topic").OutputContains("ignored file")
				require.Equal(t, before, sh.Git("rev-parse HEAD").Output())
				require.Equal(t, index, sh.Git("write-tree").Output())
			}
			require.Empty(t, sh.Git("for-each-ref refs/stackit/absorb/").Output())
			data, err := os.ReadFile(ignored)
			require.NoError(t, err)
			require.Equal(t, "notes\n", string(data))
			data, err = os.ReadFile(filepath.Join(sh.scene.Dir, "untracked.txt"))
			require.NoError(t, err)
			require.Equal(t, "keep\n", string(data))
		})
	}
}
