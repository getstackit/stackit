package git

import (
	"strings"
)

// HunkTarget represents a hunk and its target commit
type HunkTarget struct {
	Hunk        Hunk
	CommitSHA   string
	CommitIndex int // Index in the commit list (0 = newest)
}

// Edits returns the changed runs without surrounding context. Positions
// are one-based, including the insertion point of a zero-length range.
func (h Hunk) Edits() []Hunk {
	oldLine, newLine := h.OldStart, h.NewStart
	if h.OldCount == 0 {
		oldLine++
	}
	if h.NewCount == 0 {
		newLine++
	}
	var edits []Hunk
	inEdit := false
	for line := range strings.SplitSeq(h.Content, "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case ' ':
			oldLine++
			newLine++
			inEdit = false
		case '-', '+':
			if !inEdit {
				edits = append(edits, Hunk{OldStart: oldLine, NewStart: newLine})
				inEdit = true
			}
			edit := &edits[len(edits)-1]
			if line[0] == '-' {
				edit.OldCount++
				oldLine++
			} else {
				edit.NewCount++
				newLine++
			}
		}
	}
	return edits
}
