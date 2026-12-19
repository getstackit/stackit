package absorb

import (
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
)

// Reviewer returns one commit SHA per editable hunk. An empty SHA leaves it staged.
// A Confirmer passed to Action may also implement it to offer destination review.
type Reviewer interface {
	Review([]Proposal, []Destination) ([]string, error)
}

func reviewTargets(reviewer Reviewer, proposals []Proposal, tips []Destination, owners engine.CommitBranchMap, always, interactiveApply bool) error {
	var editable []Proposal
	var indices []int
	eligible := make(map[string]bool, len(tips))
	for _, tip := range tips {
		eligible[tip.SHA] = true
	}
	needsChoice := false
	for i, p := range proposals {
		if p.Hunk.Binary || p.Hunk.IsDeletedFile {
			continue
		}
		p.Branch = owners[p.SHA]
		if p.SHA == "" {
			needsChoice = true
		}
		editable = append(editable, p)
		indices = append(indices, i)
	}
	if len(editable) == 0 || (!always && (!interactiveApply || !needsChoice)) {
		return nil
	}
	choices, err := reviewer.Review(editable, tips)
	if err != nil {
		return err
	}
	if len(choices) != len(indices) {
		return errors.New("incomplete absorb review")
	}
	for i, sha := range choices {
		p := &proposals[indices[i]]
		if sha == p.SHA {
			continue
		}
		if sha != "" && !eligible[sha] {
			return fmt.Errorf("invalid destination for %s", p.Hunk.File)
		}
		p.SHA = sha
		if sha == "" {
			p.Reason = ReasonSkipped
		}
	}
	return nil
}
