package integration

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

// Use v0.32.0's JSON rather than round-tripping through today's encoder. Git
// supplies the actual object IDs for the stash commit, index and working tree.
func TestUpgradeSnapshot(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.WriteFile("file", "base\n").Git("commit -m base")
	main := sh.revParse("main")
	sh.WriteFile("file", "staged\n").WriteUnstaged("file", "unstaged\n").Run("create child -m child")
	id := sh.GetLatestSnapshotID()
	ref := "refs/stackit/undo/" + id
	capture := sh.revParse(ref)
	sh.writeRepoFile(".git/stackit/undo/"+id+".json", fmt.Sprintf(`{
		"timestamp":"2026-12-24T12:00:00Z", "command":"create", "args":["child","-m","child"],
		"current_branch":"main", "branch_shas":{"main":%q}, "metadata_shas":{}, "worktree_sha":%q
	}`, main, capture))

	sh.RunExpectError("undo --yes").OutputContains("uncommitted changes").OnBranch("child")
	require.Equal(t, capture, sh.revParse(ref))
	sh.Git("stash push -m leftover")
	stash := sh.revParse("refs/stash")
	sh.UndoLatest().OnBranch("main")
	require.Equal(t, main, sh.revParse("HEAD"))
	require.Equal(t, "staged\n", sh.Git("show :file").Output())
	require.Equal(t, "unstaged\n", sh.fileContent("file"))
	require.Equal(t, capture, sh.revParse(ref))
	require.Equal(t, stash, sh.revParse("refs/stash"))
}

func TestUpgradeConflict(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"resume", "undo", "attached", "tip", "base"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("file", "base\n").Git("commit -m base")
			sh.WriteFile("middle", "clean\n").Run("create a -m middle")
			sh.WriteFile("file", "child\n").Run("create b -m conflict")
			parent, child := sh.revParse("a"), sh.revParse("b")
			sh.Checkout("main").WriteFile("file", "trunk\n").Git("commit -m trunk")
			sh.RunExpectError("restack --all-stacks").OutputContains("Conflicted files")
			moved := sh.revParse("a")
			require.NotEqual(t, parent, moved)
			sh.writeRepoFile(".git/.stackit_continue", fmt.Sprintf(`{
				"currentBranchOverride":"b", "rebasedBranchBase":%q,
				"expectedBranchRevision":%q, "snapshotId":%q
			}`, moved, child, sh.GetLatestSnapshotID()))
			state := sh.fileContent(".git/.stackit_continue")
			sh.RunExpectError("abort --force").OutputContains("older continuation")
			require.Equal(t, state, sh.fileContent(".git/.stackit_continue"))
			require.Equal(t, moved, sh.revParse("a"))
			require.Equal(t, child, sh.revParse("b"))

			if scenario == "resume" {
				sh.WriteFile("file", "resolved\n").Run("continue").OnBranch("b")
				require.Equal(t, moved, sh.revParse("b^"))
				require.Equal(t, "resolved\n", sh.fileContent("file"))
			} else {
				sh.Git("rebase --abort")
				if scenario == "undo" {
					sh.WriteUnstaged("file", "draft\n").RunExpectError("undo --yes").OutputContains("uncommitted changes")
					require.Equal(t, state, sh.fileContent(".git/.stackit_continue"))
					sh.Git("stash push").UndoLatest().OnBranch("main")
					require.Equal(t, parent, sh.revParse("a"))
					require.Equal(t, child, sh.revParse("b"))
					sh.Run("abort --force").OutputContains("No operation in progress")
				} else {
					// A different Git operation can share two of the three
					// recorded properties. Check each before staging edits.
					onto := "a"
					switch scenario {
					case "attached":
						sh.Git("switch -c different b")
					case "tip":
						sh.Git("switch --detach b").Git("commit --allow-empty -m different")
					case "base":
						sh.Git("switch --detach b")
						onto = "main"
					}
					sh.gitAllowError("rebase", onto)
					sh.OutputContains("CONFLICT")
					sh.WriteUnstaged("file", "other resolution\n")
					index := sh.Git("ls-files -u").Output()
					sh.RunExpectError("continue --all").OutputContains("different rebase")
					require.Equal(t, index, sh.Git("ls-files -u").Output())
					require.Equal(t, child, sh.revParse("b"))
					require.Equal(t, state, sh.fileContent(".git/.stackit_continue"))
					return
				}
			}
			_, err := config.GetContinuationState(sh.Dir())
			require.Error(t, err)
		})
	}
}
