package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
)

// gitStatus returns the porcelain status of the test repo, which encodes the
// staged/unstaged/untracked classification of every change.
func (s *TestShell) gitStatus() string {
	s.t.Helper()
	s.Git("status --porcelain")
	return strings.TrimSpace(s.Output())
}

func TestRollbackPreservesIntentToAdd(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"modify", "create", "abort"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("existing.txt", "base\n").Run("create a -m 'a'")
			if operation == "abort" {
				sh.WriteFile("existing.txt", "child\n").Run("create b -m 'b'").Checkout("a")
			}
			original := sh.revParse("a")
			sh.WriteUnstaged("existing.txt", "edited\n").WriteUnstaged("new.txt", "new work\n").Git("add -N new.txt")
			before := sh.gitStatus()
			switch operation {
			case "modify":
				sh.Run("modify -a").Run("undo -y")
			case "create":
				sh.Run("create b -a -m 'b'").Run("undo -y")
			case "abort":
				sh.RunExpectError("modify -a").OutputContains("Conflicted files")
				sh.Run("abort --force")
			}
			sh.OnBranch("a")
			require.Equal(t, original, sh.revParse("a"))
			require.Equal(t, before, sh.gitStatus())
			require.Equal(t, "edited\n", sh.fileContent("existing.txt"))
			require.Equal(t, "new work\n", sh.fileContent("new.txt"))
		})
	}
}

func TestAbortRetriesAfterUntrackedCollision(t *testing.T) {
	t.Parallel()
	for _, attached := range []bool{true, false} {
		name := "detached"
		if attached {
			name = "attached"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("shared.txt", "a\n").WriteFile("victim", "original\n").Run("create a -m 'a'")
			sh.WriteFile("shared.txt", "b\n").Run("create b -m 'b'")
			sh.Checkout("a")
			original := sh.revParse("a")
			sh.Git("rm victim").WriteUnstaged("shared.txt", "amended\n")
			statusBefore := sh.gitStatus()
			sh.RunExpectError("modify -a")
			state, err := config.GetContinuationState(sh.Dir())
			require.NoError(t, err)
			require.NotEmpty(t, state.SnapshotID)
			amended := sh.revParse("a")

			// Unwind Git first, leaving stackit's rollback pending. The user
			// may or may not have checked out their branch again.
			sh.Git("rebase --abort")
			if attached {
				sh.Checkout("a")
			} else {
				sh.Git("checkout --detach a")
			}
			sh.WriteUnstaged("victim", "new work\n").RunExpectError("abort --force").OutputContains("untracked")
			require.Equal(t, amended, sh.revParse("a"))
			require.Equal(t, "new work\n", sh.fileContent("victim"))
			pending, err := config.GetContinuationState(sh.Dir())
			require.NoError(t, err, "a refused rollback must remain retryable")
			require.Equal(t, state.SnapshotID, pending.SnapshotID)

			require.NoError(t, os.Remove(filepath.Join(sh.Dir(), "victim")))
			sh.Run("abort --force").OnBranch("a")
			require.Equal(t, original, sh.revParse("a"))
			require.Equal(t, statusBefore, sh.gitStatus())
			_, err = config.GetContinuationState(sh.Dir())
			require.Error(t, err, "successful abort must clear the pending rollback")
		})
	}
}

// TestAbortRestoresWorkConsumedByModify locks in the contract that `abort` puts
// the user back where they started.
//
// Modify amends the working tree into a commit before it restacks children, so
// a conflict partway through leaves the user's edit living only inside a commit
// that abort is about to roll away. Rolling refs back is not enough: without
// the working tree coming back with them, the edit survives only in the reflog,
// which is indistinguishable from losing it for anyone who does not think to go
// looking there.
func TestAbortRestoresWorkConsumedByModify(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	// main -> a -> b, where b edits the same line a is about to.
	sh.WriteFile("shared.txt", "top\nbottom\n").
		Run("create a -m 'a commit'").
		OnBranch("a")
	sh.WriteFile("shared.txt", "top\nB EDIT\n").
		Run("create b -m 'b commit'").
		OnBranch("b")

	sh.Checkout("a")
	originalA := sh.revParse("a")

	// The edit the user is about to lose: an unstaged change to a tracked file,
	// plus a brand new file they have not staged. Neither exists anywhere but
	// on disk.
	sh.WriteUnstaged("shared.txt", "top\nA EDIT\n").
		WriteUnstaged("notes.txt", "scratch notes\n")
	statusBefore := sh.gitStatus()

	// modify -a stages both, amends them into a's commit, and conflicts
	// restacking b onto the rewritten a.
	sh.RunExpectError("modify -a").
		OutputContains("Conflicted files")

	sh.Run("abort --force").
		OutputContains("Aborting rebase").
		OutputContains("Restored the uncommitted changes")

	// Where we started: same branch, same commit, same working tree.
	sh.OnBranch("a")
	require.Equal(t, originalA, sh.revParse("a"),
		"abort must roll the amended commit back off a")
	require.Equal(t, statusBefore, sh.gitStatus(),
		"abort must restore the working tree, including the staged/unstaged split")
	require.Equal(t, "top\nA EDIT\n", sh.fileContent("shared.txt"),
		"the edit modify consumed must be back in the working tree")
	require.Equal(t, "scratch notes\n", sh.fileContent("notes.txt"),
		"an untracked file modify committed must be back on disk")
}

// TestAbortRestoresStagedWork covers the staged half of the split: work the
// user had staged must come back staged, not merely present.
func TestAbortRestoresStagedWork(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.WriteFile("shared.txt", "top\nbottom\n").
		Run("create a -m 'a commit'")
	sh.WriteFile("shared.txt", "top\nB EDIT\n").
		Run("create b -m 'b commit'")

	sh.Checkout("a")
	originalA := sh.revParse("a")

	// Staged edit plus a staged new file, the shape `git add -A` leaves behind.
	sh.WriteFile("shared.txt", "top\nA EDIT\n").
		WriteFile("extra.txt", "extra work\n")
	statusBefore := sh.gitStatus()
	require.Contains(t, statusBefore, "A  extra.txt", "precondition: the new file is staged")

	sh.RunExpectError("modify").
		OutputContains("Conflicted files")
	sh.Run("abort --force")

	require.Equal(t, originalA, sh.revParse("a"))
	require.Equal(t, statusBefore, sh.gitStatus(),
		"staged work must come back staged")
	require.Equal(t, "extra work\n", sh.fileContent("extra.txt"))
}

// TestAbortLeavesCleanWorktreeClean guards the other direction: a command that
// consumed nothing must not have anything handed back to it. A restack starts
// from a clean tree, so aborting one leaves it clean.
func TestAbortLeavesCleanWorktreeClean(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.WriteFile("shared.txt", "top\nbottom\n").
		Run("create a -m 'a commit'")
	sh.WriteFile("shared.txt", "top\nB EDIT\n").
		Run("create b -m 'b commit'")

	// Rewrite a behind b's back so the restack of b conflicts, leaving the
	// working tree clean when the restack starts.
	sh.Checkout("a").
		WriteFile("shared.txt", "top\nA EDIT\n").
		Git("commit --amend --no-edit")
	require.Empty(t, sh.gitStatus(), "precondition: the restack starts from a clean tree")
	originalA := sh.revParse("a")

	sh.RunExpectError("restack --upstack").
		OutputContains("conflict")
	sh.Run("abort --force").
		OutputNotContains("Restored the uncommitted changes")

	require.Equal(t, originalA, sh.revParse("a"))
	require.Empty(t, sh.gitStatus(), "abort must not invent working tree changes")
	require.NoFileExists(t, filepath.Join(sh.Dir(), ".git", "rebase-merge"),
		"abort must leave no rebase in progress")
}

// TestUndoRestoresWorkConsumedByModify applies the same contract to undo: it
// restores the repository to before a command, and the working tree that
// command consumed is part of that state.
func TestUndoRestoresWorkConsumedByModify(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.WriteFile("shared.txt", "top\nbottom\n").
		Run("create a -m 'a commit'")

	originalA := sh.revParse("a")
	sh.WriteUnstaged("shared.txt", "top\nA EDIT\n")
	statusBefore := sh.gitStatus()

	// No children, so this modify succeeds outright: the work is now inside a's
	// amended commit and nowhere else.
	sh.Run("modify -a")
	require.NotEqual(t, originalA, sh.revParse("a"))
	require.Empty(t, sh.gitStatus())

	sh.Run("undo --snapshot " + sh.GetLatestSnapshotID() + " --yes").
		OutputContains("Restored the uncommitted changes")

	require.Equal(t, originalA, sh.revParse("a"))
	require.Equal(t, statusBefore, sh.gitStatus())
	require.Equal(t, "top\nA EDIT\n", sh.fileContent("shared.txt"))
}

// TestUndoRefusesToOverwriteUncommittedWork covers the other direction: undo
// resets the working tree onto the restored commits, so running it with edits
// of your own in the tree would destroy them — and then merge the snapshot's
// capture into the wreckage. Refusing is the only outcome that keeps the work.
//
// Unrelated untracked files must not block undo. Files that collide with the
// snapshot are covered separately below.
func TestUndoRefusesToOverwriteUncommittedWork(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.WriteFile("shared.txt", "top\nbottom\n").
		Run("create a -m 'a commit'").
		OnBranch("a")

	// A snapshot to undo to, and a commit for undo to roll back.
	sh.WriteFile("shared.txt", "top\namended\n").
		Run("modify -m 'amended a'")
	amendedA := sh.revParse("a")

	// An untracked file alone must not block undo.
	sh.WriteUnstaged("scratch.txt", "untracked\n").
		Run("undo -y")
	require.NotEqual(t, amendedA, sh.revParse("a"),
		"an untracked file must not stop undo from rolling the amend back")
	require.Equal(t, "untracked\n", sh.fileContent("scratch.txt"),
		"undo must leave untracked files alone")

	// A tracked edit must.
	sh.WriteUnstaged("shared.txt", "top\nMY OWN WORK\n")
	beforeA := sh.revParse("a")

	sh.RunExpectError("undo -y")

	require.Equal(t, beforeA, sh.revParse("a"),
		"a refused undo must not move any ref")
	require.Equal(t, "top\nMY OWN WORK\n", sh.fileContent("shared.txt"),
		"a refused undo must leave the working tree untouched")
}

// TestAbortRestoresWorkInsideWorktree runs the same contract from a linked
// worktree, which is where stackit tells you to run `modify` for a stack it
// manages.
//
// A linked worktree's .git is a file, so a snapshot directory resolved by
// joining ".git" onto the repo root lands under a file and every snapshot
// write fails with ENOTDIR. TakeBestEffortSnapshot swallows that at debug
// level, so the whole rollback story silently evaporated in exactly the
// checkout the worktree workflow puts you in: abort reported it had no
// rollback point, and the edit modify consumed was gone.
func TestAbortRestoresWorkInsideWorktree(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())

	// main -> a -> b, where b edits the same line a is about to.
	sh.WriteFile("shared.txt", "top\nbottom\n").
		Run("create a -m 'a commit'")
	sh.WriteFile("shared.txt", "top\nB EDIT\n").
		Run("create b -m 'b commit'")

	sh.Run("worktree attach a")
	shW := sh.InWorktree(sh.GetWorktreePath("a"))

	shW.Checkout("a")
	originalA := shW.revParse("a")

	shW.WriteUnstaged("shared.txt", "top\nA EDIT\n").
		WriteUnstaged("notes.txt", "scratch notes\n")
	statusBefore := shW.gitStatus()

	shW.RunExpectError("modify -a").
		OutputContains("Conflicted files")

	shW.Run("abort --force").
		OutputContains("Restored the uncommitted changes")

	shW.OnBranch("a")
	require.Equal(t, originalA, shW.revParse("a"),
		"abort must roll the amended commit back off a")
	require.Equal(t, statusBefore, shW.gitStatus(),
		"abort must restore the worktree's own working tree")
	require.Equal(t, "top\nA EDIT\n", shW.fileContent("shared.txt"),
		"the edit modify consumed must be back in the worktree")
	require.Equal(t, "scratch notes\n", shW.fileContent("notes.txt"),
		"an untracked file modify committed must be back on disk")
}

// TestUndoWorksOutOfAConflictedRebase guards the ordering of undo's clean-tree
// check against the rebase it aborts first.
//
// A conflicted rebase leaves resolution markers in tracked files, so a
// clean-tree check placed before the abort refuses on the repository's own
// conflict state — making undo useless for the one situation people most want
// it in. The check belongs after the abort, where `git rebase --abort` has
// already put the tree back the way the rebase found it.
func TestUndoWorksOutOfAConflictedRebase(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)

	sh.WriteFile("shared.txt", "top\nbottom\n").
		Run("create a -m 'a commit'")
	sh.WriteFile("shared.txt", "top\nB EDIT\n").
		Run("create b -m 'b commit'")

	sh.Checkout("a")
	originalA := sh.revParse("a")
	sh.WriteUnstaged("shared.txt", "top\nA EDIT\n")
	statusBefore := sh.gitStatus()

	sh.RunExpectError("modify -a").
		OutputContains("Conflicted files")

	// The tree is full of conflict markers right now. Undo must still work.
	sh.Run("undo --yes").
		OutputContains("Restored the uncommitted changes")

	sh.OnBranch("a")
	require.Equal(t, originalA, sh.revParse("a"))
	require.Equal(t, statusBefore, sh.gitStatus(),
		"undo must land on the pre-command working tree, not the conflicted one")
	require.Equal(t, "top\nA EDIT\n", sh.fileContent("shared.txt"))
}

// Continuing onto another branch must retain the original command's rollback
// point even though each CLI invocation constructs a fresh engine.
func TestAbortAfterRepeatedContinueRestoresOriginalSnapshot(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	original := make(map[string]string)
	for _, branch := range []string{"a", "b", "c", "d"} {
		sh.WriteFile("shared.txt", branch+"\n").Run("create " + branch + " -m 'branch change'")
		original[branch] = sh.revParse(branch)
	}
	sh.Checkout("a").WriteUnstaged("shared.txt", "amended\n")
	statusBefore := sh.gitStatus()
	sh.RunExpectError("modify -a").OutputContains("Conflicted files")
	state, err := config.GetContinuationState(sh.Dir())
	require.NoError(t, err)
	require.NotEmpty(t, state.SnapshotID)
	snapshotID := state.SnapshotID
	for _, resolution := range []string{"resolved b\n", "resolved c\n"} {
		sh.WriteFile("shared.txt", resolution).RunExpectError("continue").OutputContains("Conflicted files")
		state, err = config.GetContinuationState(sh.Dir())
		require.NoError(t, err)
		require.Equal(t, snapshotID, state.SnapshotID)
	}
	sh.Run("abort --force").OnBranch("a")
	for branch, sha := range original {
		require.Equal(t, sha, sh.revParse(branch), branch)
	}
	require.Equal(t, statusBefore, sh.gitStatus())
	require.Equal(t, "amended\n", sh.fileContent("shared.txt"))
	sh.ExpectStackStructure(map[string]string{"a": "main", "b": "a", "c": "b", "d": "c"})
}

func TestUndoRefusesUntrackedCollisionsBeforeRestoringRefs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		tracked   string
		untracked string
	}{
		{"same path", "victim", "victim"},
		{"untracked directory", "victim", "victim/notes.txt"},
		{"untracked file blocks directory", "victim/old.txt", "victim"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(sh.Dir(), tc.tracked)), 0o750))
			sh.WriteFile("keep.txt", "keep\n").WriteFile(tc.tracked, "original\n").Run("create a -m 'original'")
			sh.Git("rm -r victim").Run("modify -m 'delete victim'")
			before := sh.revParse("a")
			require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(sh.Dir(), tc.untracked)), 0o750))
			sh.WriteUnstaged(tc.untracked, "new uncommitted work\n")
			statusBefore := sh.gitStatus()
			sh.RunExpectError("undo -y").OutputContains("untracked")
			require.Equal(t, before, sh.revParse("a"), "ref must not move when undo is refused")
			require.Equal(t, statusBefore, sh.gitStatus())
			require.Equal(t, "new uncommitted work\n", sh.fileContent(tc.untracked))
		})
	}
}

// Once Git has unwound the rebase, edits in the checkout are new work,
// even if the user returned to a branch whose tip abort will restore.
func TestAbortProtectsLocalEditsAfterManualRebaseAbort(t *testing.T) {
	t.Parallel()
	for _, branch := range []string{"a", "b"} {
		t.Run(branch, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile("draft", "base").WriteFile("shared", "a").Run("create a -m a")
			sh.WriteFile("shared", "b").Run("create b -m b")
			if branch == "b" {
				sh.WriteFile("shared", "c").Run("create c -m c")
			}
			sh.Checkout("a").WriteUnstaged("shared", "amended")
			sh.RunExpectError("modify -a").OutputContains("Conflicted files")
			if branch == "b" {
				sh.WriteFile("shared", "resolved").RunExpectError("continue").OutputContains("Conflicted files")
			}
			sh.Git("rebase --abort").Checkout(branch)
			sh.WriteFile("draft", "staged").WriteUnstaged("draft", "unstaged")
			a, b := sh.revParse("a"), sh.revParse("b")
			sh.RunExpectError("abort --force").OutputContains("uncommitted changes").OnBranch(branch)
			state, err := config.GetContinuationState(sh.Dir())
			require.NoError(t, err)
			require.False(t, state.RollbackPending)
			require.Equal(t, a, sh.revParse("a"))
			require.Equal(t, b, sh.revParse("b"))
			require.Equal(t, "staged", sh.Git("show :draft").Output())
			require.Equal(t, "unstaged", sh.fileContent("draft"))

			sh.Git("stash push").Run("abort --force").OnBranch("a")
			require.Equal(t, "amended", sh.fileContent("shared"))
		})
	}
}
