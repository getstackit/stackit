package integration

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUndoRetryAfterGitChanges(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"tracked", "staged", "collision", "peer", "commit", "stash"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("edit", "original\n").WriteFile("collision", "original\n").
				Run("create parent -m parent").
				WriteFile("edit", "captured\n").Run("create child -m child").
				Git("rm collision").Git("commit -m remove-collision")
			parent, child := sh.revParse("parent"), sh.revParse("child")
			sh.WriteUnstaged("edit", "stash me\n").
				RunExpectError("undo -y").OutputContains("you have uncommitted changes").OnBranch("child")
			require.Equal(t, child, sh.revParse("child"))
			require.Equal(t, parent, sh.revParse("parent"))
			require.Equal(t, "stash me\n", sh.fileContent("edit"))

			sh.Git("stash push -m after-refusal")
			stash := sh.revParse("refs/stash")
			switch change {
			case "tracked", "staged":
				sh.WriteUnstaged("edit", "new edit\n")
				if change == "staged" {
					sh.Git("add edit")
				}
				sh.Git("status --porcelain")
				status := sh.Output()
				sh.RunExpectError("undo -y").OutputContains("you have uncommitted changes").OnBranch("child")
				require.Equal(t, "new edit\n", sh.fileContent("edit"))
				require.Equal(t, status, sh.Git("status --porcelain").Output())
			case "collision":
				sh.WriteUnstaged("collision", "new untracked file\n").
					RunExpectError("undo -y").OutputContains("would overwrite untracked files").OnBranch("child")
				require.Equal(t, "new untracked file\n", sh.fileContent("collision"))
			case "peer":
				peer := filepath.Join(t.TempDir(), "peer")
				sh.Git("switch main").Git("worktree add '" + peer + "' child").
					RunExpectError("undo -y").OutputContains("checked out in another worktree").OnBranch("main")
				require.Equal(t, child+"\n", sh.Git("-C '"+peer+"' rev-parse HEAD").Output())
			case "commit", "stash":
				var saved string
				if change == "commit" {
					sh.WriteFile("later", "user work").Git("commit -m after-refusal").Git("tag keep")
					saved = sh.revParse("child")
					require.NotEqual(t, child, saved)
				}
				sh.Run("undo -y").OnBranch("parent")
				require.Empty(t, sh.Git("branch --list child").Output())
				if saved != "" {
					require.Equal(t, saved, sh.revParse("keep"))
				}
				require.Equal(t, "captured\n", sh.fileContent("edit"))
				require.Equal(t, "original\n", sh.fileContent("collision"))
			}
			if change != "commit" && change != "stash" {
				require.Equal(t, child, sh.revParse("child"))
			}
			require.Equal(t, parent, sh.revParse("parent"))
			require.Equal(t, stash, sh.revParse("refs/stash"))
		})
	}
}
