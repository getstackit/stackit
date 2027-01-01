package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/getstackit/stackit/internal/git"
)

// ContinuationState represents the state of a command that was interrupted by a rebase conflict
type ContinuationState struct {
	BranchesToRestack     []string `json:"branchesToRestack,omitempty"`
	BranchesToSync        []string `json:"branchesToSync,omitempty"` // For future sync command
	CurrentBranchOverride string   `json:"currentBranchOverride,omitempty"`
	RebasedBranchBase     string   `json:"rebasedBranchBase,omitempty"`
	// ExpectedBranchRevision is the branch tip before a conflict-driven rebase.
	// Continue uses it as a compare-and-swap guard so it cannot overwrite work
	// that another worktree added while the conflict was being resolved.
	ExpectedBranchRevision string `json:"expectedBranchRevision,omitempty"`
	// ReturnToBranch is the branch the interrupted command should leave the
	// user on once the conflict workflow finishes, when that differs from the
	// branch being rebased. `modify --into` sets it: it amends a downstack
	// ancestor without checking it out and promises to return you, and a
	// conflict must not silently break that. Empty means "stay on the branch
	// that was being rebased", which is the right default for every other
	// command.
	ReturnToBranch string `json:"returnToBranch,omitempty"`
	// SnapshotID names the undo snapshot taken by the command that hit this
	// conflict, and is the only snapshot `stackit abort` may roll back to.
	//
	// Without it abort restored whatever snapshot was newest on disk, which
	// for a command that took none belonged to some earlier, unrelated command
	// — aborting a conflicted reorder or delete would happily roll the repo
	// back past a `create`, deleting the branch that create had made. Empty
	// means the halted command recorded no rollback point, and abort must
	// restore nothing rather than guess.
	SnapshotID string `json:"snapshotId,omitempty"`
	// RestackMoves binds any sibling rollback to the exact changes made by this command.
	RestackMoves git.RestackMoves `json:"restackMoves,omitempty"`
	// RollbackPending marks that abort has started unwinding this conflict, so
	// a retry (for example after an untracked-file collision stopped the
	// restore) still owns abort once Git's rebase is gone. Without it, abort
	// can only tell a pending rollback from a conflict finished outside
	// stackit by whether the rebased branch still sits at
	// ExpectedBranchRevision.
	RollbackPending bool `json:"rollbackPending,omitempty"`
	// AbortRollback records which branch rewrites an abort has authorized.
	AbortRollback *AbortRollback `json:"abortRollback,omitempty"`
}

// AbortRollback binds restoration to the branch tips at the conflict checkpoint.
type AbortRollback struct {
	BranchTips map[string]string `json:"branchTips"`
	// ConflictHead is the detached tip left by the interrupted rebase.
	ConflictHead string `json:"conflictHead,omitempty"`
	// Head is the checkout's tip when Git finished unwinding.
	Head string `json:"head,omitempty"`
}

// AdvanceBranch authorizes a publication made by Stackit only when the
// published update started at the checkpointed tip.
func (r *AbortRollback) AdvanceBranch(update git.BranchRefUpdate) {
	ref := git.BranchRefName(update.Branch)
	if tip, ok := r.BranchTips[ref]; ok && tip == update.ExpectedOld {
		r.BranchTips[ref] = update.NewRevision
	}
}

// GetContinuationState reads the continuation state from disk
func GetContinuationState(repoRoot string) (*ContinuationState, error) {
	gitDir := git.GetGitDir(repoRoot)
	configPath := filepath.Join(gitDir, ".stackit_continue")
	data, err := os.ReadFile(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("no continuation state found")
		}
		return nil, fmt.Errorf("failed to read continuation state: %w", err)
	}

	var state ContinuationState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("failed to parse continuation state: %w", err)
	}
	return &state, nil
}

// PersistContinuationState writes the continuation state to disk
func PersistContinuationState(repoRoot string, state *ContinuationState) error {
	gitDir := git.GetGitDir(repoRoot)
	configPath := filepath.Join(gitDir, ".stackit_continue")
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal continuation state: %w", err)
	}
	return os.WriteFile(configPath, data, 0600)
}

// ClearContinuationState removes the continuation state file
func ClearContinuationState(repoRoot string) error {
	gitDir := git.GetGitDir(repoRoot)
	configPath := filepath.Join(gitDir, ".stackit_continue")
	err := os.Remove(configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to clear continuation state: %w", err)
	}
	return nil
}
