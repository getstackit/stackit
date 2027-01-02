package absorb

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

// Parse each diff at most once, and only as far back as we need to search.
type targetMatcher struct {
	eng     engine.Engine
	commits []git.CommitNode
	changes []map[string][]git.Hunk

	paths     map[string]bool
	windowEnd int
	window    git.ReadResults[git.DiffSummary]
	patches   map[string]string
}

// prepareWindow is called in order as the shared changes cache grows.
// Keep nearby hits lazy. For runs of edits to staged files, read patches
// directly instead of paying for both a path query and every patch.
func (m *targetMatcher) prepareWindow(ctx context.Context, i int) {
	if i < 8 || i < m.windowEnd || i+1 == len(m.commits) {
		return
	}
	m.patches = nil
	for file := range m.changes[i-1] {
		if m.paths[file] {
			m.preparePatches(ctx, i)
			return
		}
	}
	m.windowEnd = min(len(m.commits), i+min(2*i, 128))
	ranges := make([]git.RevRange, 0, m.windowEnd-i)
	for _, commit := range m.commits[i:m.windowEnd] {
		if len(commit.Parents) > 0 {
			ranges = append(ranges, git.RevRange{Base: commit.Parents[0], Head: commit.SHA})
		}
	}
	m.window = m.eng.ReadChangedFiles(ctx, ranges...)
}

// Bound speculative reads and stop before merges, which need an
// explicit first-parent diff. A failed batch falls back one at a time.
func (m *targetMatcher) preparePatches(ctx context.Context, i int) {
	end := i
	for end < min(i+16, len(m.commits)) && len(m.commits[end].Parents) == 1 {
		end++
	}
	if end-i < 2 {
		return
	}
	m.windowEnd = end
	m.window = git.ReadResults[git.DiffSummary]{}
	patches, err := m.eng.ReadCommitPatches(ctx, m.commits[i:end]...)
	if err == nil {
		m.patches = patches
	}
}

func (m *targetMatcher) needsPatch(rr git.RevRange) bool {
	diff, err := m.window.Get(rr.String())
	// DiffNames only keeps the destination of a rename. Let the existing
	// patch parser decide these cases, including when diff.renames is off.
	if err != nil || diff.HasRenames {
		return true
	}
	for _, file := range diff.Files {
		if m.paths[file] {
			return true
		}
	}
	return false
}

func (m *targetMatcher) loadChanges(ctx context.Context, i int) (map[string][]git.Hunk, error) {
	commit := m.commits[i]
	if len(commit.Parents) == 0 {
		return nil, nil
	}
	rr := git.RevRange{Base: commit.Parents[0], Head: commit.SHA}
	m.prepareWindow(ctx, i)
	diff, ok := m.patches[rr.Head]
	if !ok {
		if i < m.windowEnd && !m.needsPatch(rr) {
			return nil, nil
		}
		var err error
		diff, err = m.eng.GetDiffBetween(ctx, rr)
		if err != nil {
			return nil, err
		}
	}
	hunks, err := git.ParseDiffOutput(diff)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string][]git.Hunk)
	for _, change := range hunks {
		byPath[change.File] = append(byPath[change.File], change.Edits()...)
	}
	return byPath, nil
}

func (m *targetMatcher) find(ctx context.Context, h git.Hunk) (string, error) {
	edits := h.Edits()
	for i, commit := range m.commits {
		if i == len(m.changes) {
			byPath, err := m.loadChanges(ctx, i)
			if err != nil {
				return "", err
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
	// The first search populates the cache for every subsequent hunk.
	m.paths = make(map[string]bool)
	for _, h := range hunks {
		m.paths[h.File] = true
	}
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
