package absorb

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

// Load each diff at most once, and only as far back as we need to search.
type targetMatcher struct {
	eng     engine.Engine
	commits []git.CommitNode
	changes []map[string][]git.Hunk
}

func (m *targetMatcher) find(ctx context.Context, h git.Hunk) (string, error) {
	edits := h.Edits()
	for i, commit := range m.commits {
		if i == len(m.changes) {
			byPath := make(map[string][]git.Hunk)
			if len(commit.Parents) > 0 {
				diff, err := m.eng.GetDiffBetween(ctx, git.RevRange{Base: commit.Parents[0], Head: commit.SHA})
				if err != nil {
					return "", err
				}
				hunks, err := git.ParseDiffOutput(diff)
				if err != nil {
					return "", err
				}
				for _, change := range hunks {
					byPath[change.File] = append(byPath[change.File], change.Edits()...)
				}
			}
			m.changes = append(m.changes, byPath)
		}
		changes := m.changes[i][h.File]
		if len(changes) == 0 {
			continue
		}
		// All runs in one staged hunk must agree. Walk line positions back
		// through insertions/deletions above the edit before trying its parent.
		matches := 0
		for j, edit := range edits {
			shift := 0
			for _, change := range changes {
				start, end := change.NewStart, change.NewStart+change.NewCount
				if edit.OldStart+max(1, edit.OldCount) <= start {
					break
				}
				if edit.OldStart < end || (edit.OldCount == 0 && edit.OldStart == end) {
					if edit.OldStart < start || edit.OldStart+edit.OldCount > end {
						return "", nil
					}
					matches++
					break
				}
				shift += change.OldCount - change.NewCount
			}
			edits[j].OldStart += shift
		}
		if matches > 0 {
			if matches != len(edits) {
				return "", nil
			}
			return commit.SHA, nil
		}
	}
	return "", nil
}

// Destination is a branch tip eligible for manual assignment.
type Destination struct {
	Branch string
	SHA    string
}

// Proposal holds the suggested commit, or the reason an edit stays staged.
type Proposal struct {
	Branch string
	Hunk   git.Hunk
	SHA    string
	Reason UnabsorbableReason
}

func (m *targetMatcher) propose(ctx context.Context, hunks []git.Hunk, explicit string) ([]Proposal, error) {
	proposals := make([]Proposal, len(hunks))
	for i, h := range hunks {
		p := &proposals[i]
		p.Hunk = h
		switch {
		case h.Binary:
			p.Reason = ReasonBinary
		case h.IsDeletedFile:
			p.Reason = ReasonDeletedFile
		case explicit != "":
			p.SHA = explicit
		case h.IsNewFile:
			p.Reason = ReasonNewFile
		default:
			sha, err := m.find(ctx, h)
			if err != nil {
				return nil, fmt.Errorf("matching %s: %w", h.File, err)
			}
			p.SHA = sha
			if sha == "" {
				p.Reason = ReasonCommutesWithAll
			}
		}
	}
	return proposals, nil
}
