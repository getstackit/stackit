package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/worktree"
	"github.com/getstackit/stackit/internal/git"
)

func TestWorktreeConflicts(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("text", "a\nb\nc\nd\ne\n").WriteFile("shared", "base\n").WriteFile("old", "move me\n").Git("commit -m seed")
	sh.Run("wt run --name left -- true").Run("wt create right").Run("wt create third")
	left := sh.InWorktree(sh.GetWorktreePath("left"))
	right := sh.InWorktree(sh.GetWorktreePath("right"))
	left.WriteFile("text", "A\nb\nc\nd\ne\n").WriteFile("shared", "left\n").Git("mv old new").Run("create first -m first")
	right.WriteUnstaged("text", "a\nb\nc\nd\nE\n").WriteFile("shared", "right\n").Git("rm old")
	left.WriteUnstaged("blob", "\x00a")
	right.WriteUnstaged("blob", "\x00b")
	refs := sh.Git("show-ref").Output()
	readIndex := func(dir string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(git.GetGitDir(dir), "index"))
		require.NoError(t, err)
		return data
	}
	beforeLeft, beforeRight := readIndex(left.Dir()), readIndex(right.Dir())
	sh.Run("wt conflicts left --json")
	var report worktree.ConflictReport
	require.NoError(t, json.Unmarshal([]byte(sh.Output()), &report), sh.Output())
	require.Equal(t, "left", report.Worktree)
	require.Len(t, report.Conflicts, 1, sh.Output())
	require.Equal(t, 1, report.Independent)
	pair := report.Conflicts[0]
	require.Equal(t, "right", pair.Worktree)
	require.NotNil(t, pair.WithSession)
	require.Equal(t, "true", pair.WithSession.Tool)
	require.Equal(t, "conflict", pair.Kind)
	require.Contains(t, pair.Files, worktree.SharedFile{Path: "text", Kind: "overlap"})
	require.Contains(t, pair.Files, worktree.SharedFile{Path: "shared", Kind: "conflict"})
	require.Contains(t, pair.Files, worktree.SharedFile{Path: "blob", Kind: "conflict"})
	require.Contains(t, pair.Files, worktree.SharedFile{Path: "new", Kind: "conflict"})
	sh.Run("wt conflicts").OutputContains("OVERLAP").OutputContains("CONFLICT")
	sh.Run("state --conflicts --json")
	var state worktree.ConflictReport
	require.NoError(t, json.Unmarshal([]byte(sh.Output()), &state), sh.Output())
	require.Len(t, state.Conflicts, 1)
	require.Equal(t, 2, state.Independent)
	require.Equal(t, refs, sh.Git("show-ref").Output())
	require.Equal(t, beforeLeft, readIndex(left.Dir()))
	require.Equal(t, beforeRight, readIndex(right.Dir()))
	sh.RunExpectError("wt conflicts nonexistent")
}

func TestWorktreeConflictAncestry(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create parent")
	parent := sh.InWorktree(sh.GetWorktreePath("parent"))
	parent.WriteFile("common", "base\n").Run("create upstream -m upstream")
	sh.Run("wt create child --from upstream")
	child := sh.InWorktree(sh.GetWorktreePath("child"))
	child.WriteUnstaged("common", "edit\n")
	sh.Run("wt conflicts --json").OutputContains(`"independent_pairs":1`)
	parent.WriteUnstaged("common", "other\n")
	sh.Run("wt conflicts").OutputContains("CONFLICT").OutputContains("common")
	require.NoError(t, os.Rename(child.Dir(), child.Dir()+"-moved"))
	sh.Run("wt conflicts --json").OutputContains(`"kind":"unknown"`)
}

func TestWorktreeConflictDirectoryRename(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	require.NoError(t, os.Mkdir(filepath.Join(sh.Dir(), "old"), 0o755))
	sh.WriteFile("old/file", "original").Git("commit -m seed")
	sh.Run("wt create left").Run("wt create right")
	left := sh.InWorktree(sh.GetWorktreePath("left"))
	right := sh.InWorktree(sh.GetWorktreePath("right"))
	left.Git("mv old new").Run("create moved -m moved")
	right.WriteUnstaged("old/added", "addition")
	check := func(selector string) worktree.ConflictReport {
		t.Helper()
		sh.Run("wt conflicts " + selector + " --json")
		var report worktree.ConflictReport
		require.NoError(t, json.Unmarshal([]byte(sh.Output()), &report))
		return report
	}
	for _, selector := range []string{"left", "right"} {
		report := check(selector)
		require.Zero(t, report.Independent)
		require.Len(t, report.Conflicts, 1)
		require.Equal(t, "conflict", report.Conflicts[0].Kind)
		require.Contains(t, report.Conflicts[0].Files, worktree.SharedFile{Path: "new/added", Kind: "conflict"})
	}
	// A potential directory rename alone must not manufacture an overlap.
	right.Git("config merge.directoryRenames true")
	report := check("left")
	require.Empty(t, report.Conflicts)
	require.Equal(t, 1, report.Independent)
}
