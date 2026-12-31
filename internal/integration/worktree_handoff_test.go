package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/worktree"
)

func TestWorktreeHandoff(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt run --name api --task T-42 -- true")
	w := sh.InWorktree(sh.GetWorktreePath("api"))
	w.WriteFile("api", "initial").Run("create server -m server")
	w.WriteFile("api", "staged").WriteUnstaged("api", "unstaged").WriteUnstaged("new", "todo")
	note := filepath.Join(t.TempDir(), "note")
	require.NoError(t, os.WriteFile(note, []byte("finish integration"), 0600))
	sh.Run("wt handoff api -F " + note + " --json")
	sh.Run("wt inspect api --json")
	var i worktree.Inspection
	require.NoError(t, json.Unmarshal([]byte(sh.Output()), &i))
	require.Equal(t, "finish integration", i.Note)
	require.Equal(t, "T-42", i.Worktree.Session.Task)
	require.Len(t, i.Branches, 1)
	require.Len(t, i.Branches[0].Commits, 1)
	require.Equal(t, []string{"api"}, i.Changed)
	require.Equal(t, []string{"api"}, i.Staged)
	require.Equal(t, []string{"api"}, i.Unstaged)
	require.Equal(t, []string{"new"}, i.Untracked)
}
