package move

import (
	"context"
	"errors"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
)

// Selection contains precomputed data for validating potential move targets.
type Selection struct {
	eng    Engine
	out    output.Output
	source string

	descendants  engine.Branches
	oldParent    *engine.Branch
	oldParentRev string
}

// PrepareSelection builds the data needed for interactive onto validation.
func PrepareSelection(ctx context.Context, eng Engine, out output.Output, source string) (*Selection, error) {
	if source == "" {
		return nil, errors.New("source branch is required")
	}

	sourceBranch := eng.GetBranch(source)
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	descendants := graph.Upstack(sourceBranch, engine.IncludeCurrentBranch)

	oldParent := sourceBranch.Parent()

	// Match move.Action behavior: capture divergence point, allow empty fallback.
	oldParentRev, _ := eng.GetDivergencePoint(ctx, source)

	return &Selection{
		eng:          eng,
		out:          out,
		source:       source,
		descendants:  descendants,
		oldParent:    oldParent,
		oldParentRev: oldParentRev,
	}, nil
}

// Descendants returns the descendant branches (including the source).
func (s *Selection) Descendants() engine.Branches {
	return s.descendants
}

// ValidateOnto validates a potential move target and returns validation and rebase specs.
func (s *Selection) ValidateOnto(ctx context.Context, onto string) (*engine.RebaseValidation, []engine.RebaseSpec, error) {
	rebaseSpecs := BuildRebaseSpecs(ctx, s.eng, s.out, s.source, onto, s.oldParent, s.oldParentRev, s.descendants)

	validation, err := s.eng.ValidateRebases(ctx, rebaseSpecs, engine.ValidateRebasesOpts{})
	return validation, rebaseSpecs, err
}
