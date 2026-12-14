package engine

import "github.com/getstackit/stackit/internal/git"

// PrInfo is a detached view of the PR recorded for a branch.
type PrInfo struct {
	Number      *git.PRNumber `json:"number,omitempty"`
	Base        string        `json:"base,omitempty"`
	URL         string        `json:"url,omitempty"`
	Title       string        `json:"title,omitempty"`
	Body        string        `json:"body,omitempty"`
	State       git.PRState   `json:"state,omitempty"`
	IsDraft     bool          `json:"is_draft"`
	LockReason  LockReason    `json:"lock_reason,omitempty"`
	MergeBranch string        `json:"merge_branch,omitempty"`
	BaseSHA     string        `json:"-"` // Base tip at last submit, used to detect stale GitHub base SHAs.
}

// IsLocked reports whether the PR footer shows it as locked.
func (p PrInfo) IsLocked() bool { return p.LockReason.IsLocked() }

func clonePRNumber(n *git.PRNumber) *git.PRNumber {
	if n == nil {
		return nil
	}
	return new(*n)
}
